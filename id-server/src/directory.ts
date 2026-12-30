import type { Config } from './config'

/** The directory in D1 (migrations/): one row per id, kept after deletion. Only the API reads it. */
export interface UserRow {
  host: string
  name: string
  domain: string
  user_id: string
  display_name: string
  description: string
  created_at: number
  deleted_at: number | null
  renamed_at: number | null
  /** On the row of a renamed id's old name: the current host of the id, also after further renames. */
  moved_to: string | null
}

export type NewUser = Pick<UserRow, 'host' | 'name' | 'domain' | 'user_id' | 'display_name' | 'description' | 'created_at'>

export const userById = (db: D1Database, userId: string) =>
  db.prepare('SELECT * FROM users WHERE user_id = ? AND deleted_at IS NULL').bind(userId).first<UserRow>()

/** Whether a host is taken: by an id, or by a deleted one whose name isn't released yet. */
export async function isTaken(db: D1Database, host: string, c: Config, now = Date.now()): Promise<boolean> {
  const row = await db.prepare('SELECT deleted_at FROM users WHERE host = ?').bind(host).first<{ deleted_at: number | null }>()
  return !!row && (row.deleted_at == null || !c.nameReleaseMs || row.deleted_at + c.nameReleaseMs > now)
}

/**
 * Adds an id, replacing the row of a deleted id with the same, released name. Returns what kept it from being added:
 * the host is taken, or the user has an id already. Both are unique constraints, so that a race can't add two.
 */
export async function insertUser(db: D1Database, u: NewUser): Promise<'name_taken' | 'user_exists' | undefined> {
  try {
    await db.batch([
      db.prepare('DELETE FROM users WHERE host = ? AND deleted_at IS NOT NULL').bind(u.host),
      db.prepare('INSERT INTO users (host, name, domain, user_id, display_name, description, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)')
        .bind(u.host, u.name, u.domain, u.user_id, u.display_name, u.description, u.created_at),
    ])
  } catch (e) {
    return uniqueViolation(e)
  }
}

/** Which unique constraint an error broke; rethrows any other error. */
function uniqueViolation(e: unknown): 'name_taken' | 'user_exists' {
  const message = String((e as Error).message)
  if (!message.includes('UNIQUE')) throw e
  return message.includes('users.host') ? 'name_taken' : 'user_exists'
}

/** The old hosts of an id that is at `host` now. */
export const formerHosts = async (db: D1Database, host: string) =>
  (await db.prepare('SELECT host FROM users WHERE moved_to = ? ORDER BY deleted_at DESC').bind(host).all<{ host: string }>()).results.map(r => r.host)

/** Where the id that had this host before is now; undefined if it was never renamed away from, or its id is deleted. */
export const movedTo = async (db: D1Database, host: string) =>
  (await db.prepare('SELECT moved_to FROM users WHERE host = ?').bind(host).first<{ moved_to: string | null }>())?.moved_to ?? undefined

/** Forgets the old hosts of a deleted id, whose names stay taken, and returns them. */
export const releaseFormer = async (db: D1Database, host: string) =>
  (await db.prepare('UPDATE users SET moved_to = NULL WHERE moved_to = ? RETURNING host').bind(host).all<{ host: string }>()).results.map(r => r.host)

/**
 * Renames an id: the old row becomes a deleted one that names the new host, as the rows of its earlier names do; the
 * new one keeps the rest. Like insertUser.
 */
export async function renameUser(db: D1Database, old: UserRow, u: NewUser & { renamed_at: number }): Promise<'name_taken' | 'user_exists' | undefined> {
  try {
    await db.batch([
      db.prepare('UPDATE users SET moved_to = ? WHERE moved_to = ?').bind(u.host, old.host),
      db.prepare('UPDATE users SET deleted_at = ?, moved_to = ? WHERE host = ? AND deleted_at IS NULL').bind(u.renamed_at, u.host, old.host),
      db.prepare('DELETE FROM users WHERE host = ? AND deleted_at IS NOT NULL').bind(u.host),
      db.prepare(`INSERT INTO users (host, name, domain, user_id, display_name, description, created_at, renamed_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?)`).bind(u.host, u.name, u.domain, u.user_id, u.display_name, u.description, u.created_at, u.renamed_at),
    ])
  } catch (e) {
    return uniqueViolation(e)
  }
}

export const updateUser = (db: D1Database, userId: string, displayName: string, description: string) =>
  db.prepare('UPDATE users SET display_name = ?, description = ? WHERE user_id = ? AND deleted_at IS NULL RETURNING *')
    .bind(displayName, description, userId).first<UserRow>()

/** Marks an id as deleted. Returns its host, or undefined if the user has none. */
export const deleteUser = async (db: D1Database, userId: string, now = Date.now()) =>
  (await db.prepare('UPDATE users SET deleted_at = ? WHERE user_id = ? AND deleted_at IS NULL RETURNING host')
    .bind(now, userId).first<{ host: string }>())?.host

// --- Name moderation (names.ts) ------------------------------------------------------------

export const verdictOf = (db: D1Database, name: string) =>
  db.prepare('SELECT allowed, category, reason FROM name_verdicts WHERE name = ?').bind(name).first<{ allowed: number; category: string; reason: string }>()

export const putVerdict = (db: D1Database, name: string, v: { allowed: boolean; category: string; reason: string }, model: string, now = Date.now()) =>
  db.prepare(`INSERT INTO name_verdicts (name, allowed, category, reason, model, checked_at) VALUES (?, ?, ?, ?, ?, ?)
    ON CONFLICT (name) DO UPDATE SET allowed = excluded.allowed, category = excluded.category, reason = excluded.reason,
    model = excluded.model, checked_at = excluded.checked_at`).bind(name, v.allowed ? 1 : 0, v.category, v.reason, model, now).run()

/** The profiles (name, display name, description) the model rated, by a hash of the texts (moderation.ts). */
export const profileVerdictOf = (db: D1Database, key: string) =>
  db.prepare('SELECT allowed, field, category, reason FROM profile_verdicts WHERE key = ?').bind(key)
    .first<{ allowed: number; field: string; category: string; reason: string }>()

export const putProfileVerdict = (db: D1Database, key: string, v: { allowed: boolean; field: string; category: string; reason: string }, model: string, now = Date.now()) =>
  db.prepare(`INSERT INTO profile_verdicts (key, allowed, field, category, reason, model, checked_at) VALUES (?, ?, ?, ?, ?, ?, ?)
    ON CONFLICT (key) DO UPDATE SET allowed = excluded.allowed, field = excluded.field, category = excluded.category,
    reason = excluded.reason, model = excluded.model, checked_at = excluded.checked_at`)
    .bind(key, v.allowed ? 1 : 0, v.field, v.category, v.reason, model, now).run()

/** When the user had something rated since `since`, oldest first. */
export const checksSince = async (db: D1Database, userId: string, since: number): Promise<number[]> =>
  (await db.prepare('SELECT at FROM check_log WHERE user_id = ? AND at > ? ORDER BY at').bind(userId, since).all<{ at: number }>())
    .results.map(r => r.at)

/** Logs a rating of the user, and counts it for all users ('*') on the UTC day. Returns the count of all users, this one included. */
export async function logCheck(db: D1Database, userId: string, now: number, day: string): Promise<number> {
  const [, all] = await db.batch<{ count: number }>([
    db.prepare('INSERT INTO check_log (user_id, at) VALUES (?, ?)').bind(userId, now),
    db.prepare(`INSERT INTO name_checks (user_id, day, count) VALUES ('*', ?, 1)
      ON CONFLICT (user_id, day) DO UPDATE SET count = count + 1 RETURNING count`).bind(day),
  ])
  return all!.results[0]!.count
}

/** Drops the log entries before `since`, and the daily counts of days before `day`. */
export const pruneChecks = (db: D1Database, since: number, day: string) => db.batch([
  db.prepare('DELETE FROM check_log WHERE at < ?').bind(since),
  db.prepare('DELETE FROM name_checks WHERE day < ?').bind(day),
])
