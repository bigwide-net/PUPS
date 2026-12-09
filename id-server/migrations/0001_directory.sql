-- The directory of ids: which name belongs to which Downread user. A deleted id keeps its row (deleted_at), so that
-- its name stays taken (NAME_RELEASE_DAYS); the same Downread user can register again.
CREATE TABLE users (
  host TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  domain TEXT NOT NULL,
  user_id TEXT NOT NULL,
  display_name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  deleted_at INTEGER
);
CREATE UNIQUE INDEX users_user_id ON users (user_id) WHERE deleted_at IS NULL;
