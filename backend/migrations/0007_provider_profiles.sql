CREATE TABLE saved_endpoints(
 user_id text REFERENCES users(id) ON DELETE CASCADE,
 endpoint text NOT NULL, secret text NOT NULL, models jsonb NOT NULL, active text NOT NULL,
 PRIMARY KEY(user_id, endpoint)
);
INSERT INTO saved_endpoints SELECT user_id,endpoint,secret,models,active FROM ai_profiles;
