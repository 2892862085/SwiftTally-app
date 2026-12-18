-- 月份覆盖情况需要版本号。
--
-- PUT /reports/coverage/{month} 用 If-Match 比对 month_stats.version，并在 upsert 里写
-- version = month_stats.version + 1；0001 的 month_stats 只有 input_version 文本字段，
-- 于是每次确认覆盖都 503「读取覆盖情况失败」。
ALTER TABLE month_stats ADD COLUMN IF NOT EXISTS version BIGINT NOT NULL DEFAULT 0;