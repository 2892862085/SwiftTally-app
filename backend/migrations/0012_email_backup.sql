CREATE TABLE email_backup (
    id integer PRIMARY KEY CHECK (id = 1),
    enabled boolean NOT NULL DEFAULT false,
    recipient text NOT NULL DEFAULT '',
    send_at text NOT NULL DEFAULT '03:00',
    next_run_at timestamptz,
    last_attempt_at timestamptz,
    last_sent_at timestamptz,
    last_error text NOT NULL DEFAULT '',
    attempts integer NOT NULL DEFAULT 0,
    lease_until timestamptz,
    version bigint NOT NULL DEFAULT 1
);
INSERT INTO email_backup(id) VALUES (1);
