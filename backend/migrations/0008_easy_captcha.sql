-- Old animal challenges expire at the switch. Only keyed digests are valid now.
ALTER TABLE signup_puzzles ALTER COLUMN answer TYPE text USING answer::text;
ALTER TABLE signup_puzzles RENAME COLUMN answer TO answer_digest;
