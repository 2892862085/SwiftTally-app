-- 出站事件投递时间。
-- Worker 用 delivered_at IS NULL 取待投递事件并在投递成功后写回时间，
-- 0001 的 outbox 表缺少该列，导致每次投递都报 column "delivered_at" does not exist。
ALTER TABLE outbox ADD COLUMN IF NOT EXISTS delivered_at TIMESTAMPTZ;

-- 待投递事件的扫描走「未投递 + 到期」，与 0001 的 (state, next_run_at) 索引互补。
CREATE INDEX IF NOT EXISTS outbox_undelivered_idx ON outbox (created_at) WHERE delivered_at IS NULL;