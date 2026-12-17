-- SwiftTally 账务主库迁移 0001（PostgreSQL）
-- 依据：黑曜石笔记 10「数据模型与接口契约」
-- 约定：金额用 BIGINT 最小货币单位（分）；主库存 UTC 时间点；
--       业务日与周期按账本时区确定；还款日等日历字段存本地 DATE；
--       本内关联尽量使用 (book_id, id) 复合外键。

BEGIN;

-- ============================================================
-- 身份与账本
-- ============================================================

CREATE TABLE users (
    id            TEXT PRIMARY KEY,
    email         TEXT NOT NULL,
    display_name  TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at    TIMESTAMPTZ
);
-- 邮箱大小写不敏感唯一
CREATE UNIQUE INDEX users_email_key ON users (lower(email));

CREATE TABLE sessions (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    csrf_token  TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ NOT NULL,
    revoked_at  TIMESTAMPTZ
);
CREATE INDEX sessions_user_idx ON sessions (user_id, expires_at);

CREATE TABLE login_challenges (
    id           TEXT PRIMARY KEY,
    email_digest TEXT NOT NULL,
    email        TEXT NOT NULL,
    code_digest  TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at   TIMESTAMPTZ NOT NULL,
    consumed_at  TIMESTAMPTZ,
    attempt_count INT NOT NULL DEFAULT 0
);
CREATE INDEX login_challenges_email_idx ON login_challenges (email_digest, expires_at);

CREATE TABLE user_settings (
    user_id             TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    hide_amounts        BOOLEAN NOT NULL DEFAULT false,
    reminder_enabled    BOOLEAN NOT NULL DEFAULT true,
    ai_enabled          BOOLEAN NOT NULL DEFAULT false,
    offline_enabled     BOOLEAN NOT NULL DEFAULT false,
    version             BIGINT NOT NULL DEFAULT 1,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE books (
    id           TEXT PRIMARY KEY,
    kind         TEXT NOT NULL CHECK (kind IN ('personal', 'pair')),
    name         TEXT NOT NULL,
    currency     TEXT NOT NULL DEFAULT 'CNY',
    timezone     TEXT NOT NULL DEFAULT 'Asia/Shanghai',
    state        TEXT NOT NULL DEFAULT 'active'
                 CHECK (state IN ('inviting', 'active', 'frozen')),
    change_seq   BIGINT NOT NULL DEFAULT 0,
    version      BIGINT NOT NULL DEFAULT 1,
    owner_id     TEXT NOT NULL REFERENCES users(id),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX books_owner_idx ON books (owner_id, state);
CREATE INDEX books_seq_idx ON books (id, change_seq);

CREATE TABLE members (
    id         TEXT PRIMARY KEY,
    book_id    TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       TEXT NOT NULL CHECK (role IN ('owner', 'partner')),
    state      TEXT NOT NULL DEFAULT 'active'
               CHECK (state IN ('pending', 'active', 'left')),
    joined_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    left_at    TIMESTAMPTZ,
    UNIQUE (book_id, id),
    UNIQUE (book_id, user_id)
);
CREATE INDEX members_user_idx ON members (user_id, state);

-- 邀请：服务端只保留邀请码摘要
CREATE TABLE invites (
    id           TEXT PRIMARY KEY,
    book_id      TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    inviter_id   TEXT NOT NULL REFERENCES users(id),
    digest       TEXT NOT NULL UNIQUE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at   TIMESTAMPTZ NOT NULL,
    consumed_at  TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ,
    version      BIGINT NOT NULL DEFAULT 1
);
CREATE INDEX invites_book_idx ON invites (book_id, expires_at);

-- 审批：确认动作绑定对象版本和人，不能代签
CREATE TABLE approvals (
    id              TEXT PRIMARY KEY,
    book_id         TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    kind            TEXT NOT NULL,
    subject_id      TEXT NOT NULL,
    subject_version BIGINT NOT NULL,
    initiator_id    TEXT NOT NULL REFERENCES users(id),
    reviewer_id     TEXT NOT NULL REFERENCES users(id),
    status          TEXT NOT NULL DEFAULT 'pending'
                    CHECK (status IN ('pending', 'approved', 'rejected', 'cancelled', 'expired')),
    summary         TEXT NOT NULL DEFAULT '',
    payload         JSONB NOT NULL DEFAULT '{}'::jsonb,
    expires_at      TIMESTAMPTZ NOT NULL,
    decided_at      TIMESTAMPTZ,
    version         BIGINT NOT NULL DEFAULT 1,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (book_id, id)
);
CREATE INDEX approvals_reviewer_idx ON approvals (book_id, reviewer_id, status);
CREATE INDEX approvals_subject_idx ON approvals (book_id, subject_id);

-- ============================================================
-- 分类与账户
-- ============================================================

-- 唯一键：账本 + 收支方向 + 父级键 + 规范化名
CREATE TABLE categories (
    id              TEXT PRIMARY KEY,
    book_id         TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    kind            TEXT NOT NULL CHECK (kind IN ('income', 'expense')),
    parent_id       TEXT,
    parent_key      TEXT NOT NULL DEFAULT '',   -- 一级分类用空串根键
    name            TEXT NOT NULL,
    normalized_name TEXT NOT NULL,
    icon            TEXT NOT NULL DEFAULT '',
    sort_order      INT NOT NULL DEFAULT 0,
    pinned          BOOLEAN NOT NULL DEFAULT false,
    archived_at     TIMESTAMPTZ,
    last_used_at    TIMESTAMPTZ,
    version         BIGINT NOT NULL DEFAULT 1,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by      TEXT REFERENCES users(id),
    UNIQUE (book_id, id),
    UNIQUE (book_id, kind, parent_key, normalized_name)
);
CREATE INDEX categories_book_idx ON categories (book_id, kind, archived_at);

-- class: ordinary 普通 / credit 借贷 / long_term 长期借贷
CREATE TABLE accounts (
    id                    TEXT PRIMARY KEY,
    book_id               TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    owner_id              TEXT NOT NULL REFERENCES users(id),
    name                  TEXT NOT NULL,
    class                 TEXT NOT NULL DEFAULT 'ordinary'
                          CHECK (class IN ('ordinary', 'credit', 'long_term')),
    subtype               TEXT NOT NULL DEFAULT '',
    currency              TEXT NOT NULL DEFAULT 'CNY',
    baseline_at           TIMESTAMPTZ,
    baseline_minor        BIGINT,
    limit_minor           BIGINT NOT NULL DEFAULT 0,
    revolving             BOOLEAN NOT NULL DEFAULT false,
    used_principal_minor  BIGINT NOT NULL DEFAULT 0,
    frozen_minor          BIGINT NOT NULL DEFAULT 0,
    restore_rule          TEXT NOT NULL DEFAULT '',
    include_in_forecast   BOOLEAN NOT NULL DEFAULT true,
    archived_at           TIMESTAMPTZ,
    version               BIGINT NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by            TEXT REFERENCES users(id),
    UNIQUE (book_id, id)
);
CREATE INDEX accounts_book_idx ON accounts (book_id, class, archived_at);

-- ============================================================
-- 流水、版本、变动、分摊
-- ============================================================

CREATE TABLE entries (
    id              TEXT PRIMARY KEY,
    book_id         TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    kind            TEXT NOT NULL
                    CHECK (kind IN ('expense', 'income', 'transfer', 'borrow',
                                    'repayment', 'refund', 'reimbursement',
                                    'adjustment', 'settlement')),
    status          TEXT NOT NULL DEFAULT 'posted'
                    CHECK (status IN ('pending_review', 'posted', 'voided', 'disputed')),
    current_version BIGINT NOT NULL DEFAULT 1,
    source          TEXT NOT NULL DEFAULT 'web'
                    CHECK (source IN ('web', 'assistant', 'mcp', 'import', 'worker')),
    origin_id       TEXT,
    group_id        TEXT,
    disputed        BOOLEAN NOT NULL DEFAULT false,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by      TEXT REFERENCES users(id),
    voided_at       TIMESTAMPTZ,
    version         BIGINT NOT NULL DEFAULT 1,
    UNIQUE (book_id, id)
);
CREATE INDEX entries_book_time_idx ON entries (book_id, created_at DESC, id DESC);
CREATE INDEX entries_origin_idx ON entries (book_id, origin_id);

CREATE TABLE entry_revisions (
    id            TEXT PRIMARY KEY,
    book_id       TEXT NOT NULL,
    entry_id      TEXT NOT NULL,
    revision      BIGINT NOT NULL,
    amount_minor  BIGINT NOT NULL,
    currency      TEXT NOT NULL DEFAULT 'CNY',
    occurred_at   TIMESTAMPTZ NOT NULL,
    category_id   TEXT,
    account_id    TEXT,
    to_account_id TEXT,
    merchant      TEXT NOT NULL DEFAULT '',
    note          TEXT NOT NULL DEFAULT '',
    reason        TEXT NOT NULL DEFAULT '',
    tags          JSONB NOT NULL DEFAULT '[]'::jsonb,
    reimbursable_minor BIGINT NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by    TEXT REFERENCES users(id),
    UNIQUE (book_id, entry_id, revision),
    FOREIGN KEY (book_id, entry_id) REFERENCES entries(book_id, id) ON DELETE CASCADE
);
CREATE INDEX entry_revisions_time_idx ON entry_revisions (book_id, occurred_at DESC, entry_id DESC);
CREATE INDEX entry_revisions_cat_idx ON entry_revisions (book_id, category_id, occurred_at);

-- 有符号增减；纠错用反向记录；每条原变动最多被冲回一次
CREATE TABLE movements (
    id           TEXT PRIMARY KEY,
    book_id      TEXT NOT NULL,
    revision_id  TEXT NOT NULL REFERENCES entry_revisions(id) ON DELETE CASCADE,
    account_id   TEXT NOT NULL,
    delta_minor  BIGINT NOT NULL,
    effective_at TIMESTAMPTZ NOT NULL,
    reverses_id  TEXT REFERENCES movements(id),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (book_id, account_id) REFERENCES accounts(book_id, id)
);
CREATE INDEX movements_account_idx ON movements (book_id, account_id, effective_at);
CREATE INDEX movements_revision_idx ON movements (book_id, revision_id);
-- 每条原变动最多被冲回一次
CREATE UNIQUE INDEX movements_reverses_once ON movements (reverses_id)
    WHERE reverses_id IS NOT NULL;

-- 每人每版一行；实付合计与应担合计分别等于总额
CREATE TABLE splits (
    id          TEXT PRIMARY KEY,
    book_id     TEXT NOT NULL,
    revision_id TEXT NOT NULL REFERENCES entry_revisions(id) ON DELETE CASCADE,
    member_id   TEXT NOT NULL,
    paid_minor  BIGINT NOT NULL DEFAULT 0,
    share_minor BIGINT NOT NULL DEFAULT 0,
    UNIQUE (revision_id, member_id),
    FOREIGN KEY (book_id, member_id) REFERENCES members(book_id, id)
);
CREATE INDEX splits_book_idx ON splits (book_id, member_id);

CREATE TABLE entry_tags (
    book_id  TEXT NOT NULL,
    entry_id TEXT NOT NULL,
    tag      TEXT NOT NULL,
    PRIMARY KEY (entry_id, tag),
    FOREIGN KEY (book_id, entry_id) REFERENCES entries(book_id, id) ON DELETE CASCADE
);

-- ============================================================
-- 借贷：账单规则、账单、分期、贷款、期次、还款分配、额度事件
-- ============================================================

CREATE TABLE billing_rules (
    id                  TEXT PRIMARY KEY,
    book_id             TEXT NOT NULL,
    account_id          TEXT NOT NULL,
    close_day           INT NOT NULL CHECK (close_day BETWEEN 1 AND 31),
    inclusive           BOOLEAN NOT NULL DEFAULT true,
    due_mode            TEXT NOT NULL
                        CHECK (due_mode IN ('fixed_day', 'days_after', 'month_end', 'manual')),
    month_offset        INT NOT NULL DEFAULT 0,
    due_day             INT,
    days_after_close    INT,
    remind_before_close INT NOT NULL DEFAULT 0,
    month_end_lead      INT NOT NULL DEFAULT 0,
    remind_before_due   JSONB NOT NULL DEFAULT '[]'::jsonb,
    notify_at           TEXT NOT NULL DEFAULT '09:00',
    valid_from          DATE NOT NULL,
    version             BIGINT NOT NULL DEFAULT 1,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (book_id, account_id, valid_from),
    FOREIGN KEY (book_id, account_id) REFERENCES accounts(book_id, id) ON DELETE CASCADE
);

-- 同一账户同一账期唯一
CREATE TABLE statements (
    id                TEXT PRIMARY KEY,
    book_id           TEXT NOT NULL,
    account_id        TEXT NOT NULL,
    period_start      DATE NOT NULL,
    period_end        DATE NOT NULL,
    close_date        DATE NOT NULL,
    due_date          DATE NOT NULL,
    total_minor       BIGINT NOT NULL DEFAULT 0,
    minimum_minor     BIGINT NOT NULL DEFAULT 0,
    paid_minor        BIGINT NOT NULL DEFAULT 0,
    financed_minor    BIGINT NOT NULL DEFAULT 0,
    state             TEXT NOT NULL DEFAULT 'open'
                      CHECK (state IN ('open', 'issued', 'partial', 'paid', 'overdue')),
    version           BIGINT NOT NULL DEFAULT 1,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (book_id, account_id, period_start),
    FOREIGN KEY (book_id, account_id) REFERENCES accounts(book_id, id) ON DELETE CASCADE
);
CREATE INDEX statements_book_idx ON statements (book_id, account_id, close_date DESC);

-- 账单原始项目：按实际入账归集链查询消费、退款、转分期来源
CREATE TABLE statement_items (
    id           TEXT PRIMARY KEY,
    book_id      TEXT NOT NULL,
    statement_id TEXT NOT NULL REFERENCES statements(id) ON DELETE CASCADE,
    revision_id  TEXT NOT NULL REFERENCES entry_revisions(id) ON DELETE CASCADE,
    amount_minor BIGINT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (statement_id, revision_id)
);

CREATE TABLE loan_contracts (
    id              TEXT PRIMARY KEY,
    book_id         TEXT NOT NULL,
    account_id      TEXT NOT NULL,
    principal_minor BIGINT NOT NULL,
    method          TEXT NOT NULL
                    CHECK (method IN ('interest_first', 'equal_principal',
                                      'equal_payment', 'custom')),
    term_months     BIGINT NOT NULL,
    first_due_on    DATE NOT NULL,
    annual_rate     TEXT NOT NULL DEFAULT '0',
    version         BIGINT NOT NULL DEFAULT 1,
    state           TEXT NOT NULL DEFAULT 'active'
                    CHECK (state IN ('preview', 'active', 'superseded', 'closed')),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (book_id, id),
    FOREIGN KEY (book_id, account_id) REFERENCES accounts(book_id, id) ON DELETE CASCADE
);

CREATE TABLE rate_periods (
    id            TEXT PRIMARY KEY,
    book_id       TEXT NOT NULL,
    contract_id   TEXT NOT NULL REFERENCES loan_contracts(id) ON DELETE CASCADE,
    effective_on  DATE NOT NULL,
    annual_rate   TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (contract_id, effective_on)
);

CREATE TABLE installment_plans (
    id                   TEXT PRIMARY KEY,
    book_id              TEXT NOT NULL,
    account_id           TEXT NOT NULL,
    source_entry_id      TEXT,
    source_statement_id  TEXT,
    financed_minor       BIGINT NOT NULL,
    terms                BIGINT NOT NULL,
    first_due_on         DATE NOT NULL,
    fee_mode             TEXT NOT NULL DEFAULT 'per_term'
                         CHECK (fee_mode IN ('per_term', 'at_end', 'manual')),
    state                TEXT NOT NULL DEFAULT 'active'
                         CHECK (state IN ('preview', 'active', 'superseded', 'closed')),
    version              BIGINT NOT NULL DEFAULT 1,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (book_id, id),
    FOREIGN KEY (book_id, account_id) REFERENCES accounts(book_id, id) ON DELETE CASCADE
);

-- 统一表示卡账单余额、分期和贷款
-- 一个来源版本与期号唯一
CREATE TABLE debt_dues (
    id               TEXT PRIMARY KEY,
    book_id          TEXT NOT NULL,
    account_id       TEXT NOT NULL,
    source_type      TEXT NOT NULL
                     CHECK (source_type IN ('statement', 'installment', 'loan', 'manual')),
    source_id        TEXT NOT NULL,
    schedule_version BIGINT NOT NULL DEFAULT 1,
    sequence         BIGINT NOT NULL,
    due_on           DATE NOT NULL,
    principal_minor  BIGINT NOT NULL DEFAULT 0,
    interest_minor   BIGINT NOT NULL DEFAULT 0,
    fee_minor        BIGINT NOT NULL DEFAULT 0,
    paid_principal_minor  BIGINT NOT NULL DEFAULT 0,
    paid_interest_minor   BIGINT NOT NULL DEFAULT 0,
    paid_fee_minor        BIGINT NOT NULL DEFAULT 0,
    state            TEXT NOT NULL DEFAULT 'future'
                     CHECK (state IN ('future', 'open', 'partial', 'settled', 'overdue', 'voided')),
    version          BIGINT NOT NULL DEFAULT 1,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (book_id, source_type, source_id, schedule_version, sequence),
    UNIQUE (book_id, id),
    FOREIGN KEY (book_id, account_id) REFERENCES accounts(book_id, id) ON DELETE CASCADE
);
CREATE INDEX debt_dues_book_due_idx ON debt_dues (book_id, due_on, state);
CREATE INDEX debt_dues_account_idx ON debt_dues (book_id, account_id, due_on);

-- 每笔每期一行，支持跨期和部分还款；更正时冲回原分配
CREATE TABLE repayment_allocations (
    id              TEXT PRIMARY KEY,
    book_id         TEXT NOT NULL,
    revision_id     TEXT NOT NULL REFERENCES entry_revisions(id) ON DELETE CASCADE,
    due_id          TEXT NOT NULL,
    principal_minor BIGINT NOT NULL DEFAULT 0,
    interest_minor  BIGINT NOT NULL DEFAULT 0,
    fee_minor       BIGINT NOT NULL DEFAULT 0,
    reversed_at     TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (book_id, due_id) REFERENCES debt_dues(book_id, id)
);
CREATE INDEX repayment_alloc_due_idx ON repayment_allocations (book_id, due_id);

-- 循环额度占用、恢复、冻结和冲销；按来源变动与类型去重
CREATE TABLE limit_events (
    id           TEXT PRIMARY KEY,
    book_id      TEXT NOT NULL,
    account_id   TEXT NOT NULL,
    revision_id  TEXT,
    kind         TEXT NOT NULL
                 CHECK (kind IN ('occupy', 'restore', 'freeze', 'reverse', 'confirm')),
    delta_minor  BIGINT NOT NULL,
    confirmed_at TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (book_id, account_id) REFERENCES accounts(book_id, id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX limit_events_dedupe ON limit_events (book_id, revision_id, kind)
    WHERE revision_id IS NOT NULL;
CREATE INDEX limit_events_account_idx ON limit_events (book_id, account_id, created_at DESC);

-- ============================================================
-- 预算、周期账单、目标
-- ============================================================

CREATE TABLE budgets (
    id            TEXT PRIMARY KEY,
    book_id       TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    period_month  TEXT NOT NULL,   -- YYYY-MM
    limit_minor   BIGINT NOT NULL DEFAULT 0,
    version       BIGINT NOT NULL DEFAULT 1,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (book_id, period_month)
);

CREATE TABLE budget_lines (
    id          TEXT PRIMARY KEY,
    budget_id   TEXT NOT NULL REFERENCES budgets(id) ON DELETE CASCADE,
    category_id TEXT,
    limit_minor BIGINT NOT NULL DEFAULT 0,
    version     BIGINT NOT NULL DEFAULT 1
);

CREATE TABLE schedules (
    id            TEXT PRIMARY KEY,
    book_id       TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    name          TEXT NOT NULL,
    kind          TEXT NOT NULL DEFAULT 'expense',
    frequency     TEXT NOT NULL
                  CHECK (frequency IN ('monthly', 'weekly', 'yearly', 'once')),
    anchor_day    INT,
    amount_minor  BIGINT NOT NULL,
    account_id    TEXT,
    category_id   TEXT,
    active        BOOLEAN NOT NULL DEFAULT true,
    version       BIGINT NOT NULL DEFAULT 1,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX schedules_book_idx ON schedules (book_id, active);

-- 规则与日期唯一
CREATE TABLE occurrences (
    id              TEXT PRIMARY KEY,
    book_id         TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    rule_id         TEXT REFERENCES schedules(id) ON DELETE CASCADE,
    debt_due_id     TEXT,
    due_date        DATE NOT NULL,
    amount_minor    BIGINT NOT NULL,
    remaining_minor BIGINT NOT NULL,
    state           TEXT NOT NULL DEFAULT 'pending'
                    CHECK (state IN ('pending', 'partial', 'matched', 'skipped', 'overdue')),
    version         BIGINT NOT NULL DEFAULT 1,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (book_id, rule_id, due_date),
    FOREIGN KEY (book_id, debt_due_id) REFERENCES debt_dues(book_id, id)
);
CREATE INDEX occurrences_book_date_idx ON occurrences (book_id, due_date);

CREATE TABLE goals (
    id            TEXT PRIMARY KEY,
    book_id       TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    name          TEXT NOT NULL,
    mode          TEXT NOT NULL
                  CHECK (mode IN ('saving', 'spending', 'combo')),
    target_minor  BIGINT NOT NULL DEFAULT 0,
    cap_minor     BIGINT NOT NULL DEFAULT 0,
    deadline      DATE,
    priority      INT NOT NULL DEFAULT 0,
    state         TEXT NOT NULL DEFAULT 'active'
                  CHECK (state IN ('pending', 'active', 'paused', 'reached', 'using', 'archived')),
    version       BIGINT NOT NULL DEFAULT 1,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by    TEXT REFERENCES users(id),
    UNIQUE (book_id, id)
);
CREATE INDEX goals_book_idx ON goals (book_id, state);

CREATE TABLE goal_members (
    id            TEXT PRIMARY KEY,
    book_id       TEXT NOT NULL,
    goal_id       TEXT NOT NULL,
    member_id     TEXT NOT NULL,
    pledge_minor  BIGINT NOT NULL DEFAULT 0,
    published     BOOLEAN NOT NULL DEFAULT false,
    version       BIGINT NOT NULL DEFAULT 1,
    UNIQUE (goal_id, member_id),
    FOREIGN KEY (book_id, goal_id) REFERENCES goals(book_id, id) ON DELETE CASCADE,
    FOREIGN KEY (book_id, member_id) REFERENCES members(book_id, id)
);

-- 留钱与花钱分开
CREATE TABLE goal_events (
    id           TEXT PRIMARY KEY,
    book_id      TEXT NOT NULL,
    goal_id      TEXT NOT NULL,
    member_id    TEXT,
    type         TEXT NOT NULL
                 CHECK (type IN ('reserve', 'release', 'move', 'declare')),
    delta_minor  BIGINT NOT NULL,
    source_ref   TEXT,
    account_id   TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by   TEXT REFERENCES users(id),
    FOREIGN KEY (book_id, goal_id) REFERENCES goals(book_id, id) ON DELETE CASCADE
);
CREATE INDEX goal_events_goal_idx ON goal_events (book_id, goal_id, created_at DESC);

CREATE TABLE allocations (
    id           TEXT PRIMARY KEY,
    book_id      TEXT NOT NULL,
    goal_id      TEXT NOT NULL,
    revision_id  TEXT NOT NULL REFERENCES entry_revisions(id) ON DELETE CASCADE,
    amount_minor BIGINT NOT NULL,
    version      BIGINT NOT NULL DEFAULT 1,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (book_id, id),
    FOREIGN KEY (book_id, goal_id) REFERENCES goals(book_id, id) ON DELETE CASCADE
);
CREATE INDEX allocations_goal_idx ON allocations (book_id, goal_id);
CREATE INDEX allocations_revision_idx ON allocations (book_id, revision_id);

-- 私有账户预留明细；聚合可重建
CREATE TABLE reservations (
    id              TEXT PRIMARY KEY,
    book_id         TEXT NOT NULL,
    owner_id        TEXT NOT NULL REFERENCES users(id),
    account_id      TEXT NOT NULL,
    goal_id         TEXT,
    reserved_minor  BIGINT NOT NULL DEFAULT 0,
    event_id        TEXT REFERENCES goal_events(id) ON DELETE CASCADE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (book_id, account_id) REFERENCES accounts(book_id, id)
);
CREATE INDEX reservations_account_idx ON reservations (book_id, account_id);

-- ============================================================
-- 存钱计划、月均、自动任务
-- ============================================================

CREATE TABLE plans (
    id              TEXT PRIMARY KEY,
    book_id         TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    goal_id         TEXT NOT NULL,
    input_version   TEXT NOT NULL,
    assumptions     JSONB NOT NULL DEFAULT '{}'::jsonb,
    -- 契约 Plan.mode：三档试算结果
    mode            TEXT NOT NULL DEFAULT 'on_time'
                    CHECK (mode IN ('easy', 'on_time', 'early')),
    status          TEXT NOT NULL DEFAULT 'simulated'
                    CHECK (status IN ('simulated', 'active', 'stale', 'superseded')),
    shortfall_minor BIGINT NOT NULL DEFAULT 0,
    reaches_on      DATE,
    version         BIGINT NOT NULL DEFAULT 1,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (book_id, id),
    FOREIGN KEY (book_id, goal_id) REFERENCES goals(book_id, id) ON DELETE CASCADE
);
CREATE INDEX plans_goal_idx ON plans (book_id, goal_id, status);

CREATE TABLE plan_steps (
    id                  TEXT PRIMARY KEY,
    book_id             TEXT NOT NULL,
    plan_id             TEXT NOT NULL,
    due_on              DATE NOT NULL,
    planned_minor       BIGINT NOT NULL DEFAULT 0,
    -- 该期存完之后预计的最低自由现金，可为负
    minimum_free_minor  BIGINT,
    actual_event_id     TEXT REFERENCES goal_events(id),
    state               TEXT NOT NULL DEFAULT 'planned'
                        CHECK (state IN ('planned', 'saved', 'skipped')),
    version             BIGINT NOT NULL DEFAULT 1,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (plan_id, due_on),
    FOREIGN KEY (book_id, plan_id) REFERENCES plans(book_id, id) ON DELETE CASCADE
);
-- 同一事件只可绑定一次
CREATE UNIQUE INDEX plan_steps_event_once ON plan_steps (actual_event_id)
    WHERE actual_event_id IS NOT NULL;

CREATE TABLE month_stats (
    id                 TEXT PRIMARY KEY,
    book_id            TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    owner_scope        TEXT NOT NULL DEFAULT '',
    month              TEXT NOT NULL,   -- YYYY-MM
    net_expense_minor  BIGINT NOT NULL DEFAULT 0,
    coverage           TEXT NOT NULL DEFAULT 'missing'
                       CHECK (coverage IN ('complete', 'missing', 'pending_review', 'confirmed_zero')),
    input_version      TEXT NOT NULL DEFAULT '',
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (book_id, owner_scope, month)
);

CREATE TABLE plan_policies (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    book_id         TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    -- 契约 Policy.mode：off 撤回授权
    mode            TEXT NOT NULL DEFAULT 'suggest_only'
                    CHECK (mode IN ('off', 'suggest_only', 'auto_update')),
    goal_ids        JSONB NOT NULL DEFAULT '[]'::jsonb,
    run_day         INT NOT NULL DEFAULT 1 CHECK (run_day BETWEEN 1 AND 31),
    local_time      TEXT NOT NULL DEFAULT '09:00',
    tz              TEXT NOT NULL DEFAULT 'Asia/Shanghai',
    window_months   TEXT NOT NULL DEFAULT '3'
                    CHECK (window_months IN ('3', '6', '12', 'all')),
    floor_minor     BIGINT NOT NULL DEFAULT 0 CHECK (floor_minor >= 0),
    cap_minor       BIGINT NOT NULL DEFAULT 0 CHECK (cap_minor >= 0),
    allow_increase  BOOLEAN NOT NULL DEFAULT false,
    notify          BOOLEAN NOT NULL DEFAULT true,
    consent_version BIGINT NOT NULL DEFAULT 0,
    next_run_at     TIMESTAMPTZ,
    revoked_at      TIMESTAMPTZ,
    version         BIGINT NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, book_id)
);

CREATE TABLE plan_runs (
    id                  TEXT PRIMARY KEY,
    book_id             TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    user_id             TEXT NOT NULL REFERENCES users(id),
    run_month           TEXT NOT NULL,   -- YYYY-MM
    run_key             TEXT NOT NULL,
    -- 契约 Run.state
    state               TEXT NOT NULL DEFAULT 'pending'
                        CHECK (state IN ('pending', 'running', 'finished', 'failed', 'cancelled')),
    -- 契约 RunResult.status
    result_status       TEXT
                        CHECK (result_status IN ('applied', 'suggested', 'blocked',
                                                 'failed', 'unchanged')),
    consent_version     BIGINT NOT NULL DEFAULT 0,
    input_version       TEXT NOT NULL DEFAULT '',
    plan_version        BIGINT,
    candidate_id        TEXT,
    old_planned_minor   BIGINT,
    new_planned_minor   BIGINT,
    average_expense_minor BIGINT,
    saved_delta_minor   BIGINT NOT NULL DEFAULT 0,
    reason_codes        JSONB NOT NULL DEFAULT '[]'::jsonb,
    version             BIGINT NOT NULL DEFAULT 1,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    applied_at          TIMESTAMPTZ,
    -- 同一授权人、账本、运行月份只创建一个定时任务
    UNIQUE (user_id, book_id, run_month),
    UNIQUE (run_key)
);

CREATE TABLE plan_candidates (
    id                    TEXT PRIMARY KEY,
    run_id                TEXT NOT NULL REFERENCES plan_runs(id) ON DELETE CASCADE,
    book_id               TEXT NOT NULL,
    input_version         TEXT NOT NULL,
    expected_plan_version BIGINT NOT NULL,
    consent_version       BIGINT NOT NULL,
    payload               JSONB NOT NULL DEFAULT '{}'::jsonb,
    old_planned_minor     BIGINT NOT NULL DEFAULT 0,
    new_planned_minor     BIGINT NOT NULL DEFAULT 0,
    reason_codes          JSONB NOT NULL DEFAULT '[]'::jsonb,
    expires_at            TIMESTAMPTZ NOT NULL,
    consumed_at           TIMESTAMPTZ,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ============================================================
-- 共同账本：结算、争议、私账关联
-- ============================================================

CREATE TABLE settlements (
    id           TEXT PRIMARY KEY,
    book_id      TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    from_member  TEXT NOT NULL,
    to_member    TEXT NOT NULL,
    amount_minor BIGINT NOT NULL,
    basis_seq    BIGINT NOT NULL,
    state        TEXT NOT NULL DEFAULT 'proposed'
                 CHECK (state IN ('proposed', 'sent', 'confirmed', 'rejected', 'stale')),
    reason       TEXT NOT NULL DEFAULT '',
    proposed_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    sent_at      TIMESTAMPTZ,
    confirmed_at TIMESTAMPTZ,
    version      BIGINT NOT NULL DEFAULT 1,
    UNIQUE (book_id, id),
    FOREIGN KEY (book_id, from_member) REFERENCES members(book_id, id),
    FOREIGN KEY (book_id, to_member) REFERENCES members(book_id, id)
);
CREATE INDEX settlements_book_idx ON settlements (book_id, proposed_at DESC);

CREATE TABLE disputes (
    id           TEXT PRIMARY KEY,
    book_id      TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    entry_id     TEXT NOT NULL,
    raised_by    TEXT NOT NULL REFERENCES users(id),
    reason       TEXT NOT NULL DEFAULT '',
    state        TEXT NOT NULL DEFAULT 'open'
                 CHECK (state IN ('open', 'resolved')),
    raised_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    resolved_at  TIMESTAMPTZ,
    version      BIGINT NOT NULL DEFAULT 1,
    FOREIGN KEY (book_id, entry_id) REFERENCES entries(book_id, id) ON DELETE CASCADE
);
CREATE INDEX disputes_book_idx ON disputes (book_id, state);

-- 所有者专属映射；共同查询不连接私人表
CREATE TABLE private_links (
    id                TEXT PRIMARY KEY,
    owner_id          TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    personal_book_id  TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    shared_entry_id   TEXT NOT NULL,
    private_entry_id  TEXT,
    share_minor       BIGINT NOT NULL DEFAULT 0,
    shared_version    BIGINT NOT NULL DEFAULT 1,
    synced_at         TIMESTAMPTZ,
    stale             BOOLEAN NOT NULL DEFAULT false,
    version           BIGINT NOT NULL DEFAULT 1,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (owner_id, shared_entry_id)
);
CREATE INDEX private_links_owner_idx ON private_links (owner_id, personal_book_id);

-- ============================================================
-- 导入、附件、导出、模板
-- ============================================================

CREATE TABLE import_batches (
    id          TEXT PRIMARY KEY,
    book_id     TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    owner_id    TEXT NOT NULL REFERENCES users(id),
    source      TEXT NOT NULL DEFAULT '',
    source_account TEXT NOT NULL DEFAULT '',
    state       TEXT NOT NULL DEFAULT 'preview'
                CHECK (state IN ('preview', 'committed', 'partial', 'rolled_back')),
    expires_at  TIMESTAMPTZ NOT NULL,
    version     BIGINT NOT NULL DEFAULT 1,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    committed_at TIMESTAMPTZ
);
CREATE INDEX import_batches_book_idx ON import_batches (book_id, state, expires_at);

CREATE TABLE import_rows (
    id                TEXT PRIMARY KEY,
    batch_id          TEXT NOT NULL REFERENCES import_batches(id) ON DELETE CASCADE,
    book_id           TEXT NOT NULL,
    row_no            INT NOT NULL,
    origin            TEXT NOT NULL DEFAULT '',
    source_account    TEXT NOT NULL DEFAULT '',
    external_event_id TEXT,
    fingerprint       TEXT NOT NULL DEFAULT '',
    -- 契约 ImportFinding.state
    state             TEXT NOT NULL DEFAULT 'ready'
                      CHECK (state IN ('ready', 'duplicate', 'review', 'invalid',
                                       'posted', 'rolled_back', 'blocked')),
    entry_id          TEXT,
    error_code        TEXT,
    error_message     TEXT,
    payload           JSONB NOT NULL DEFAULT '{}'::jsonb,
    UNIQUE (batch_id, row_no)
);
-- 有来源事件号则按本和来源组合去重
CREATE UNIQUE INDEX import_rows_external_key ON import_rows (book_id, origin, source_account, external_event_id)
    WHERE external_event_id IS NOT NULL AND state = 'posted';
CREATE INDEX import_rows_batch_idx ON import_rows (batch_id, state);

CREATE TABLE attachments (
    id          TEXT PRIMARY KEY,
    book_id     TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    owner_id    TEXT NOT NULL REFERENCES users(id),
    object_key  TEXT NOT NULL,
    filename    TEXT NOT NULL DEFAULT '',
    mime_type   TEXT NOT NULL DEFAULT '',
    size_bytes  BIGINT NOT NULL DEFAULT 0,
    state       TEXT NOT NULL DEFAULT 'pending'
                CHECK (state IN ('pending', 'ready', 'deleted')),
    entry_id    TEXT,
    expires_at  TIMESTAMPTZ,
    version     BIGINT NOT NULL DEFAULT 1,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX attachments_owner_idx ON attachments (book_id, owner_id, state);

CREATE TABLE export_jobs (
    id          TEXT PRIMARY KEY,
    book_id     TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    requester_id TEXT NOT NULL REFERENCES users(id),
    format      TEXT NOT NULL CHECK (format IN ('json', 'csv')),
    scope       JSONB NOT NULL DEFAULT '{}'::jsonb,
    -- 契约 ExportJob.status
    state       TEXT NOT NULL DEFAULT 'queued'
                CHECK (state IN ('queued', 'running', 'ready', 'failed', 'expired')),
    object_key  TEXT,
    filename    TEXT NOT NULL DEFAULT '',
    error_message TEXT,
    expires_at  TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at TIMESTAMPTZ
);
CREATE INDEX export_jobs_book_idx ON export_jobs (book_id, requester_id, state);

CREATE TABLE templates (
    id           TEXT PRIMARY KEY,
    book_id      TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    owner_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         TEXT NOT NULL DEFAULT '',
    kind         TEXT NOT NULL DEFAULT 'expense',
    account_id   TEXT,
    category_id  TEXT,
    amount_minor BIGINT,
    version      BIGINT NOT NULL DEFAULT 1,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX templates_owner_idx ON templates (book_id, owner_id);

-- ============================================================
-- 助手、草稿、连接与授权
-- ============================================================

CREATE TABLE conversations (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    book_id    TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX conversations_owner_idx ON conversations (owner_id, book_id);

CREATE TABLE messages (
    id              TEXT PRIMARY KEY,
    conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    book_id         TEXT NOT NULL,
    role            TEXT NOT NULL CHECK (role IN ('user', 'assistant')),
    content         TEXT NOT NULL DEFAULT '',
    draft_ids       JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX messages_conv_idx ON messages (conversation_id, created_at);

CREATE TABLE drafts (
    id              TEXT PRIMARY KEY,
    book_id         TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    owner_id        TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    client_id       TEXT,
    origin          TEXT NOT NULL DEFAULT 'assistant'
                    CHECK (origin IN ('assistant', 'mcp')),
    input           JSONB NOT NULL DEFAULT '{}'::jsonb,
    warnings        JSONB NOT NULL DEFAULT '[]'::jsonb,
    -- 契约 Draft.status
    state           TEXT NOT NULL DEFAULT 'pending_review'
                    CHECK (state IN ('incomplete', 'pending_review', 'awaiting_approval',
                                     'posted', 'expired', 'cancelled')),
    missing         JSONB NOT NULL DEFAULT '[]'::jsonb,
    posted_entry_id TEXT,
    approval_id     TEXT,
    request_key     TEXT,
    expires_at      TIMESTAMPTZ NOT NULL,
    version         BIGINT NOT NULL DEFAULT 1,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (book_id, id)
);
CREATE INDEX drafts_owner_idx ON drafts (book_id, owner_id, state, expires_at);
-- 同一连接同一账本内 request_id 去重
CREATE UNIQUE INDEX drafts_request_key ON drafts (book_id, client_id, request_key)
    WHERE request_key IS NOT NULL;

CREATE TABLE connections (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    client_name     TEXT NOT NULL DEFAULT '',
    client_id       TEXT NOT NULL DEFAULT '',
    -- 契约 Connection.state
    state           TEXT NOT NULL DEFAULT 'active'
                    CHECK (state IN ('pending', 'active', 'revoked', 'expired')),
    -- OAuth 已同意的范围，授权不得超出
    oauth_scopes    JSONB NOT NULL DEFAULT '[]'::jsonb,
    consent_version BIGINT NOT NULL DEFAULT 1,
    expires_at      TIMESTAMPTZ,
    revoked_at      TIMESTAMPTZ,
    version         BIGINT NOT NULL DEFAULT 1,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX connections_user_idx ON connections (user_id, state);

CREATE TABLE grants (
    id            TEXT PRIMARY KEY,
    connection_id TEXT NOT NULL REFERENCES connections(id) ON DELETE CASCADE,
    book_id       TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    scopes        JSONB NOT NULL DEFAULT '[]'::jsonb,
    state         TEXT NOT NULL DEFAULT 'active'
                  CHECK (state IN ('pending', 'active', 'revoked', 'expired')),
    expires_at    TIMESTAMPTZ,
    version       BIGINT NOT NULL DEFAULT 1,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at    TIMESTAMPTZ,
    UNIQUE (connection_id, book_id)
);
CREATE INDEX grants_book_idx ON grants (book_id, state);

-- ============================================================
-- 幂等、审计、出站事件、通知、归档
-- ============================================================

CREATE TABLE requests (
    id           TEXT PRIMARY KEY,
    actor_id     TEXT NOT NULL,
    book_id      TEXT,
    request_key  TEXT NOT NULL,
    method       TEXT NOT NULL,
    path         TEXT NOT NULL,
    query        TEXT NOT NULL DEFAULT '',
    payload_hash TEXT NOT NULL,
    status       TEXT NOT NULL DEFAULT 'in_progress'
                 CHECK (status IN ('in_progress', 'succeeded', 'failed')),
    status_code  INT,
    response     JSONB,
    result_ref   TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at  TIMESTAMPTZ,
    -- 幂等键按调用主体、连接、账本隔离
    UNIQUE (actor_id, book_id, request_key)
);
CREATE INDEX requests_created_idx ON requests (created_at);

CREATE TABLE audit_logs (
    id         TEXT PRIMARY KEY,
    book_id    TEXT,
    actor_id   TEXT,
    action     TEXT NOT NULL,
    subject    TEXT NOT NULL DEFAULT '',
    result     TEXT NOT NULL DEFAULT 'ok',
    detail     JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX audit_logs_book_idx ON audit_logs (book_id, created_at DESC);
CREATE INDEX audit_logs_action_idx ON audit_logs (book_id, action, created_at DESC);

CREATE TABLE outbox (
    id          TEXT PRIMARY KEY,
    book_id     TEXT,
    event_id    TEXT NOT NULL UNIQUE,
    topic       TEXT NOT NULL,
    payload     JSONB NOT NULL DEFAULT '{}'::jsonb,
    state       TEXT NOT NULL DEFAULT 'pending'
                CHECK (state IN ('pending', 'sent', 'failed')),
    next_run_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    attempts    INT NOT NULL DEFAULT 0,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX outbox_pending_idx ON outbox (state, next_run_at);

CREATE TABLE notices (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    book_id    TEXT,
    kind       TEXT NOT NULL,
    title      TEXT NOT NULL DEFAULT '',
    body       TEXT NOT NULL DEFAULT '',
    target_id  TEXT,
    payload    JSONB NOT NULL DEFAULT '{}'::jsonb,
    read_at    TIMESTAMPTZ,
    version    BIGINT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX notices_owner_idx ON notices (owner_id, read_at, created_at DESC);

-- 提醒：期次提醒按用户、期次、日期与渠道合并
CREATE TABLE reminders (
    id           TEXT PRIMARY KEY,
    owner_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    book_id      TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    due_id       TEXT,
    purpose      TEXT NOT NULL,
    scheduled_on DATE NOT NULL,
    channel      TEXT NOT NULL DEFAULT 'inbox',
    status       TEXT NOT NULL DEFAULT 'pending'
                 CHECK (status IN ('pending', 'sent', 'cancelled')),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (owner_id, due_id, scheduled_on, channel)
);
CREATE INDEX reminders_pending_idx ON reminders (status, scheduled_on);

CREATE TABLE archives (
    id          TEXT PRIMARY KEY,
    book_id     TEXT NOT NULL,
    owner_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    object_key  TEXT NOT NULL DEFAULT '',
    summary     JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX archives_owner_idx ON archives (owner_id, created_at DESC);

-- 增量变更：按账本递增序号
CREATE TABLE change_log (
    id          BIGSERIAL PRIMARY KEY,
    book_id     TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    seq         BIGINT NOT NULL,
    subject     TEXT NOT NULL,
    subject_id  TEXT NOT NULL,
    action      TEXT NOT NULL,
    payload     JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (book_id, seq)
);
CREATE INDEX change_log_book_seq_idx ON change_log (book_id, seq);

COMMIT;
