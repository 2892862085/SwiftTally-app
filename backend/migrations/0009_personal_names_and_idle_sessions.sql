-- Only the original, never-renamed personal book was created by signup.
-- Extra personal books and partner books keep their explicit names.
ALTER TABLE books ADD COLUMN follows_owner_name boolean NOT NULL DEFAULT false;
WITH original AS (
  SELECT DISTINCT ON (owner_id) id FROM books WHERE kind = 'personal'
  ORDER BY owner_id, created_at, id
)
UPDATE books b SET follows_owner_name = true,
  name = u.display_name || '的账本',
  version = b.version + CASE WHEN b.name <> u.display_name || '的账本' THEN 1 ELSE 0 END
FROM users u, original
WHERE b.owner_id = u.id AND b.id = original.id AND b.version = 1
  AND b.name LIKE '%的账本' AND u.deleted_at IS NULL;

-- Earlier sessions were issued for 30 days without an idle limit.
UPDATE sessions SET expires_at = now() + interval '30 minutes'
WHERE revoked_at IS NULL AND expires_at > now() + interval '30 minutes';
