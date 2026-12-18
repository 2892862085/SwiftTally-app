-- 额度事件去重索引必须是完整唯一索引。
--
-- 0001 把 limit_events_dedupe 建成带 WHERE 的部分索引，而 entries/repayment 里的
-- 写入用 `ON CONFLICT (book_id, revision_id, kind) DO NOTHING`：PostgreSQL 只能按完整
-- 唯一索引推断冲突目标，遇到部分索引会直接报 42P10，表现为所有信用卡消费、贷款还款
-- 都返回 503「占用额度失败」。这里改成不含谓词的唯一索引：
-- 仍保留「同一版本同一动作只记一次」的约束；revision_id 为 NULL 的手工调整行在
-- PostgreSQL 唯一索引里互不相等，因此照样可以写多条。
--
-- 重建前先清掉可能已经存在的重复行（保留最早一条）。
DELETE FROM limit_events a
 USING limit_events b
 WHERE a.book_id = b.book_id
   AND a.revision_id IS NOT NULL
   AND a.revision_id = b.revision_id
   AND a.kind = b.kind
   AND a.created_at > b.created_at;

DROP INDEX IF EXISTS limit_events_dedupe;

CREATE UNIQUE INDEX limit_events_dedupe ON limit_events (book_id, revision_id, kind);