-- What the language model said about a whole profile: the name, the display name and the description, rated together
-- (src/moderation.ts). The key is a SHA-256 hash of the three texts, so the texts themselves are not kept here; an
-- unchanged profile is never rated twice. `field` is the text the refusal is about.
CREATE TABLE profile_verdicts (
  key TEXT PRIMARY KEY,
  allowed INTEGER NOT NULL,
  field TEXT NOT NULL,
  category TEXT NOT NULL,
  reason TEXT NOT NULL,
  model TEXT NOT NULL,
  checked_at INTEGER NOT NULL
);

-- When each user had something rated by the model, for the limit of CHECKS_PER_USER in 24 hours. Rows older than a day
-- are pruned.
CREATE TABLE check_log (
  user_id TEXT NOT NULL,
  at INTEGER NOT NULL
);
CREATE INDEX check_log_user ON check_log (user_id, at);
