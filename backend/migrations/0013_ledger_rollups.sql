-- 保留全部原始流水。只在升级时回填一次，之后在记账事务内增减合计。
-- 回填期间阻止并发写入，避免在安装触发器前漏记。
LOCK TABLE entries, entry_revisions, movements, splits IN SHARE ROW EXCLUSIVE MODE;

CREATE TABLE daily_expenses (
    book_id TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    day DATE NOT NULL,
    net_minor BIGINT NOT NULL,
    PRIMARY KEY (book_id, day)
);

-- 历史账本允许填入无法识别的时区，与 Context.Loc 的回退一致。
CREATE FUNCTION ledger_day(at_time TIMESTAMPTZ, tz TEXT) RETURNS DATE
LANGUAGE plpgsql STABLE AS $$
BEGIN
    RETURN (at_time AT TIME ZONE tz)::date;
EXCEPTION WHEN invalid_parameter_value THEN
    RETURN (at_time AT TIME ZONE INTERVAL '+08:00')::date;
END;
$$;

INSERT INTO daily_expenses (book_id, day, net_minor)
SELECT e.book_id, ledger_day(r.occurred_at, b.timezone),
       sum(CASE WHEN e.kind = 'expense' THEN r.amount_minor ELSE -r.amount_minor END)
FROM entries e JOIN books b ON b.id = e.book_id
JOIN entry_revisions r ON (r.book_id,r.entry_id,r.revision) = (e.book_id,e.id,e.current_version)
WHERE e.status = 'posted' AND e.kind IN ('expense','refund','reimbursement')
GROUP BY 1,2;

-- 变动表是追加式的。冲回行也计入合计，已作废的整笔排除（包括导入撤回）。
CREATE TABLE account_totals (
    book_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    delta_minor BIGINT NOT NULL,
    PRIMARY KEY (book_id, account_id),
    FOREIGN KEY (book_id,account_id) REFERENCES accounts(book_id,id) ON DELETE CASCADE
);

INSERT INTO account_totals (book_id, account_id, delta_minor)
SELECT m.book_id, m.account_id, sum(m.delta_minor)
FROM movements m JOIN entry_revisions r ON r.id = m.revision_id AND r.book_id = m.book_id
JOIN entries e ON e.book_id = r.book_id AND e.id = r.entry_id
WHERE e.status <> 'voided'
GROUP BY 1,2;

CREATE FUNCTION record_movement() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO account_totals (book_id,account_id,delta_minor)
    SELECT NEW.book_id, NEW.account_id, NEW.delta_minor
    FROM entry_revisions r JOIN entries e ON e.book_id = r.book_id AND e.id = r.entry_id
    WHERE r.id = NEW.revision_id AND r.book_id = NEW.book_id AND e.status <> 'voided'
    ON CONFLICT (book_id,account_id) DO UPDATE
    SET delta_minor = account_totals.delta_minor + EXCLUDED.delta_minor;
    RETURN NEW;
END;
$$;

CREATE TRIGGER movement_inserted AFTER INSERT ON movements
FOR EACH ROW EXECUTE FUNCTION record_movement();

CREATE FUNCTION apply_expense(e entries, direction INTEGER) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    IF e.status = 'posted' AND e.kind IN ('expense','refund','reimbursement') THEN
        INSERT INTO daily_expenses (book_id,day,net_minor)
        SELECT e.book_id, ledger_day(r.occurred_at, b.timezone),
               direction * CASE WHEN e.kind = 'expense' THEN r.amount_minor ELSE -r.amount_minor END
        FROM entry_revisions r JOIN books b ON b.id = r.book_id
        WHERE (r.book_id,r.entry_id,r.revision) = (e.book_id,e.id,e.current_version)
        ON CONFLICT (book_id,day) DO UPDATE
        SET net_minor = daily_expenses.net_minor + EXCLUDED.net_minor;
    END IF;
END;
$$;

-- 先写主表再写首版。更正和恢复先追加版本，在切换 current_version 时生效。
CREATE FUNCTION record_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM apply_expense(e, 1) FROM entries e
    WHERE (e.book_id,e.id,e.current_version) = (NEW.book_id,NEW.entry_id,NEW.revision);
    RETURN NEW;
END;
$$;

CREATE TRIGGER revision_inserted AFTER INSERT ON entry_revisions
FOR EACH ROW EXECUTE FUNCTION record_revision();

-- 共同账本的整本往来只累计有效版本。争议中的分摊不参与结算。
CREATE TABLE member_totals (
    book_id TEXT NOT NULL,
    member_id TEXT NOT NULL,
    paid_minor BIGINT NOT NULL,
    share_minor BIGINT NOT NULL,
    PRIMARY KEY (book_id, member_id),
    FOREIGN KEY (book_id,member_id) REFERENCES members(book_id,id) ON DELETE CASCADE
);

INSERT INTO member_totals (book_id,member_id,paid_minor,share_minor)
SELECT sp.book_id,sp.member_id,sum(sp.paid_minor),sum(sp.share_minor)
FROM splits sp JOIN entry_revisions r ON r.id=sp.revision_id AND r.book_id=sp.book_id
JOIN entries e ON (e.book_id,e.id,e.current_version) = (r.book_id,r.entry_id,r.revision)
WHERE e.status='posted' AND NOT e.disputed AND e.kind IN ('expense','refund')
GROUP BY 1,2;

CREATE FUNCTION apply_splits(e entries, direction INTEGER, only_member TEXT DEFAULT NULL)
RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    IF e.status = 'posted' AND NOT e.disputed AND e.kind IN ('expense','refund') THEN
        INSERT INTO member_totals (book_id,member_id,paid_minor,share_minor)
        SELECT sp.book_id,sp.member_id,sp.paid_minor*direction,sp.share_minor*direction
        FROM entry_revisions r JOIN splits sp ON r.id=sp.revision_id AND r.book_id=sp.book_id
        WHERE (r.book_id,r.entry_id,r.revision) = (e.book_id,e.id,e.current_version)
          AND (only_member IS NULL OR sp.member_id=only_member)
        ORDER BY sp.member_id
        ON CONFLICT (book_id,member_id) DO UPDATE
        SET paid_minor = member_totals.paid_minor + EXCLUDED.paid_minor,
            share_minor = member_totals.share_minor + EXCLUDED.share_minor;
    END IF;
END;
$$;

CREATE FUNCTION record_split() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM apply_splits(e,1,NEW.member_id)
    FROM entry_revisions r JOIN entries e ON (e.book_id,e.id,e.current_version) = (r.book_id,r.entry_id,r.revision)
    WHERE r.id=NEW.revision_id AND r.book_id=NEW.book_id;
    RETURN NEW;
END;
$$;

CREATE TRIGGER split_inserted AFTER INSERT ON splits
FOR EACH ROW EXECUTE FUNCTION record_split();

CREATE FUNCTION switch_entry() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (OLD.status,OLD.current_version,OLD.kind) <> (NEW.status,NEW.current_version,NEW.kind) THEN
        PERFORM apply_expense(OLD, -1);
        PERFORM apply_expense(NEW, 1);
    END IF;
    PERFORM apply_splits(OLD, -1);
    PERFORM apply_splits(NEW, 1);
    IF (OLD.status = 'voided') <> (NEW.status = 'voided') THEN
        INSERT INTO account_totals (book_id,account_id,delta_minor)
        SELECT m.book_id, m.account_id, sum(m.delta_minor) * CASE WHEN NEW.status = 'voided' THEN -1 ELSE 1 END
        FROM entry_revisions r JOIN movements m ON m.revision_id = r.id AND m.book_id = r.book_id
        WHERE r.book_id = NEW.book_id AND r.entry_id = NEW.id
        GROUP BY m.book_id,m.account_id ORDER BY m.account_id
        ON CONFLICT (book_id,account_id) DO UPDATE
        SET delta_minor = account_totals.delta_minor + EXCLUDED.delta_minor;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER entry_changed AFTER UPDATE OF status,current_version,kind,disputed ON entries
FOR EACH ROW EXECUTE FUNCTION switch_entry();

-- CSV 预检先定位同一时刻、同金额的候选行。
CREATE INDEX entry_revisions_similar_idx ON entry_revisions (book_id,occurred_at,amount_minor);
CREATE INDEX entries_group_idx ON entries (book_id,group_id) WHERE group_id IS NOT NULL;
CREATE INDEX entries_disputed_idx ON entries (book_id) WHERE disputed OR status = 'disputed';
