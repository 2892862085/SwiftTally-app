-- 试算、日程和意向单不是流水。独立版本避免投票等操作使进行中的结算失效。
CREATE SEQUENCE planner_version_seq;

CREATE TABLE planner_items (
    book_id TEXT NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('calendar', 'date', 'salary', 'cool')),
    author_id TEXT NOT NULL REFERENCES users(id),
    data JSONB NOT NULL,
    likes TEXT[] NOT NULL DEFAULT '{}',
    version BIGINT NOT NULL DEFAULT nextval('planner_version_seq'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (book_id, id)
);

-- 用流水 ID 而不是金额快照关联。更正、作废及跨月退款均以当前有效版本为准。
-- 删除计划只能解除关联，不能删除已入账的流水。
CREATE TABLE planner_links (
    book_id TEXT NOT NULL,
    item_id TEXT NOT NULL,
    entry_id TEXT NOT NULL,
    PRIMARY KEY (book_id, entry_id),
    FOREIGN KEY (book_id, item_id) REFERENCES planner_items(book_id, id) ON DELETE CASCADE,
    FOREIGN KEY (book_id, entry_id) REFERENCES entries(book_id, id) ON DELETE CASCADE
);
CREATE INDEX planner_links_item_idx ON planner_links (book_id, item_id);
