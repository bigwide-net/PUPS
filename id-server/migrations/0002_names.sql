-- Renaming ids: when an id was last renamed, and which host a renamed id moved to (on the row of its old name).
ALTER TABLE users ADD COLUMN renamed_at INTEGER;
ALTER TABLE users ADD COLUMN moved_to TEXT;

-- What the language model said about a name (src/moderation.ts), so that no name is rated twice. Delete a row to have
-- a name rated again, or change `allowed` to correct a verdict.
CREATE TABLE name_verdicts (
  name TEXT PRIMARY KEY,
  allowed INTEGER NOT NULL,
  category TEXT NOT NULL,
  reason TEXT NOT NULL,
  model TEXT NOT NULL,
  checked_at INTEGER NOT NULL
);

-- How many names each user had rated per UTC day; user_id '*' counts all users.
CREATE TABLE name_checks (
  user_id TEXT NOT NULL,
  day TEXT NOT NULL,
  count INTEGER NOT NULL,
  PRIMARY KEY (user_id, day)
);
