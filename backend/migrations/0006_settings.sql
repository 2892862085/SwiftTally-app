-- Authentication, per-user model credentials and short-lived installation documents.
ALTER TABLE users ADD COLUMN is_admin boolean NOT NULL DEFAULT false,
 ADD COLUMN banned boolean NOT NULL DEFAULT false,
 ADD COLUMN last_login_at timestamptz, ADD COLUMN login_ip text NOT NULL DEFAULT '',
 ADD COLUMN login_browser text NOT NULL DEFAULT '';
UPDATE users SET is_admin=true WHERE id=(SELECT id FROM users
 WHERE password_hash IS NOT NULL AND deleted_at IS NULL ORDER BY created_at,id LIMIT 1);
CREATE TABLE site_settings(
 id int PRIMARY KEY CHECK(id=1), config jsonb NOT NULL DEFAULT '{}',
 version bigint NOT NULL DEFAULT 1
);
INSERT INTO site_settings(id) VALUES(1);
CREATE TABLE signup_codes(
 email text PRIMARY KEY, digest text NOT NULL, attempts int NOT NULL DEFAULT 0,
 expires_at timestamptz NOT NULL, next_at timestamptz NOT NULL, sent boolean NOT NULL DEFAULT false
);
CREATE TABLE signup_puzzles(id text PRIMARY KEY, answer int NOT NULL, expires_at timestamptz NOT NULL);
CREATE TABLE signup_limits(ip text PRIMARY KEY, attempts int NOT NULL, until_at timestamptz NOT NULL);
CREATE TABLE ai_profiles(
 user_id text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 endpoint text NOT NULL, secret text NOT NULL, models jsonb NOT NULL, active text NOT NULL,
 version bigint NOT NULL DEFAULT 1
);
ALTER TABLE connections ADD COLUMN allowed_tools jsonb,
 ADD COLUMN can_write boolean NOT NULL DEFAULT false;
CREATE TABLE agent_documents(
 digest text PRIMARY KEY, connection_id text NOT NULL REFERENCES connections(id) ON DELETE CASCADE,
 ciphertext text NOT NULL, expires_at timestamptz NOT NULL
);
ALTER TABLE categories ADD COLUMN automatic boolean NOT NULL DEFAULT false;
CREATE INDEX category_revision_idx ON entry_revisions(book_id,category_id,entry_id,revision);

ALTER TABLE drafts ADD COLUMN payload_digest text NOT NULL DEFAULT '';
CREATE VIEW category_catalog AS
 SELECT c.* FROM categories c WHERE NOT c.automatic OR EXISTS(
 SELECT 1 FROM entry_revisions rv JOIN entries e ON e.id=rv.entry_id AND e.book_id=rv.book_id AND e.current_version=rv.revision
 WHERE rv.book_id=c.book_id AND rv.category_id=c.id AND e.status<>'voided')
 OR EXISTS (SELECT 1 FROM templates t WHERE t.book_id=c.book_id AND t.category_id=c.id)
 OR EXISTS (SELECT 1 FROM schedules sc WHERE sc.book_id=c.book_id AND sc.category_id=c.id AND sc.active)
 OR EXISTS (SELECT 1 FROM budget_lines bl WHERE bl.category_id=c.id);
