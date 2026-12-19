-- 只给现有个人本补齐缺少的钱包。保留同名账户的余额、类型和停用状态。
INSERT INTO accounts (id, book_id, owner_id, name, class, subtype, currency, created_at, created_by)
SELECT 'acc_' || replace(gen_random_uuid()::text, '-', ''),
       b.id, b.owner_id, w.name, 'ordinary', 'wallet', b.currency,
       statement_timestamp() + w.position * interval '1 microsecond', b.owner_id
FROM books b
JOIN users u ON u.id = b.owner_id AND u.deleted_at IS NULL
CROSS JOIN (VALUES ('支付宝', 0), ('微信支付', 1)) AS w(name, position)
WHERE b.kind = 'personal' AND b.state = 'active'
  AND NOT EXISTS (
      SELECT 1 FROM accounts a WHERE a.book_id = b.id AND btrim(a.name) = w.name
  );
