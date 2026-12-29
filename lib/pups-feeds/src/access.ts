import { archivePath, type FeedPathEntry, FeedError, isFeedPath, type JsonObject, keptFileOwner, parseJson, parseJsonFeed } from './kept'

/**
 * Restricted feeds: a feed file whose `_access` names the domains that may read it. The restriction covers the
 * feed file, its archives and its comment feeds. Every doubt counts as restricted: an unknown level, or an `_access`
 * that isn't valid. The server checks the readers (pups-ui's identity-check.ts).
 *
 * The feed file decides, for all of them. Archives and comment feeds only say `{"level": "restricted"}`, without the
 * domains: that keeps them closed if the feed file is lost, e.g. because it was deleted outside PUPS.
 */

/** The link property that announces a restricted feed in host-meta.json (Site Profiles). */
export const ACCESS_PROP = 'https://bigwide.net/ns/access'
/** A list has at most this many domains: restricted feeds are for small groups, such as families or friends (Restricted Feeds). */
export const MAX_DOMAINS = 100

const DOMAIN = /^(?=.{4,253}$)(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+(?!\d+$)[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/
/** Whether `v` is a member's domain as `_access.domains` lists it: a lowercase ASCII host name with at least two labels, no IP address. */
export const isDomain = (v: unknown): v is string => typeof v == 'string' && DOMAIN.test(v)

const isObject = (v: unknown): v is JsonObject => typeof v == 'object' && v != null && !Array.isArray(v)

/** The domains that may read a restricted feed, besides the owner; undefined if the feed is public. */
export function readersOf(doc: unknown): string[] | undefined {
  if (!isObject(doc) || !('_access' in doc)) return
  const a = doc._access
  if (!isObject(a)) return []
  return a.level === 'public' ? undefined : Array.isArray(a.domains) ? a.domains.filter(isDomain) : []
}

/** readersOf() a stored feed file. One that names `_access` but isn't valid JSON, e.g. after an edit by hand, is restricted too. */
export function readersOfText(text: string | undefined): string[] | undefined {
  if (text == undefined) return
  try {
    return readersOf(parseJson(text))
  } catch {
    return text.includes('"_access"') ? [] : undefined
  }
}

const bad = (message: string) => new FeedError(400, 'invalid_access', `_access: ${message} (Restricted Feeds)`)

/**
 * Checks the `_access` of a feed file that an app PUT, against the stored one: throws 400 if it isn't valid, and 409 if
 * the stored feed is restricted and the new file would open it without saying so.
 */
export function checkAccess(body: unknown, kept: boolean, storedText: string | undefined) {
  const has = isObject(body) && '_access' in body
  if (readersOfText(storedText) && !(has && kept))
    throw new FeedError(409, 'access_missing', 'This feed is restricted. Send its _access and _pups along, or open it with "level": "public" in _access first (Restricted Feeds).')
  if (!has) return
  const a = body._access
  if (!isObject(a)) throw bad('must be an object')
  if (a.level !== 'restricted' && a.level !== 'public') throw bad('level must be restricted or public')
  if (a.level == 'restricted' && !kept) throw bad('this server restricts only the feeds it keeps, with "_pups": { "pupsControlled": true }')
  if (a.autoApprove !== undefined && typeof a.autoApprove != 'boolean') throw bad('autoApprove must be true or false')
  if (a.domains === undefined && a.level == 'public') return
  if (!Array.isArray(a.domains) || a.domains.length > MAX_DOMAINS) throw bad(`domains must be an array of at most ${MAX_DOMAINS} domains`)
  const wrong = a.domains.find(d => !isDomain(d))
  if (wrong !== undefined) throw bad(`${JSON.stringify(wrong).slice(0, 100)} is not a domain, such as alice.example.com`)
}

/**
 * The feed file whose access `path` has: the feed file itself, or the one of an archive or a comment feed. Upper and
 * lower case are the same here, as they are for some file systems.
 */
export function accessOwner(path: string, wellKnown: FeedPathEntry[]): string | undefined {
  // NFKC too: some file systems also fold characters such as ſ to s.
  const lower = path.normalize('NFKC').toLowerCase(), entries = wellKnown.map(e => ({ ...e, path: e.path.toLowerCase() }))
  const owner = isFeedPath(lower, entries) ? lower : keptFileOwner(lower, entries)
  const i = owner == undefined ? -1 : entries.findIndex(e => e.path.endsWith('/') ? owner.startsWith(e.path) : owner == e.path)
  return i < 0 ? undefined : wellKnown[i]!.path + owner!.slice(entries[i]!.path.length)
}

/** Whether a stored feed file says who may read the feed: it exists and is a JSON object. */
function decides(text: string | undefined) {
  try {
    return text != undefined && isObject(parseJson(text))
  } catch {
    return false
  }
}

/**
 * The restricted feed that `path` belongs to and the domains that may read it; undefined if everybody may read `path`.
 * If the feed file is missing or broken, an archive or comment feed that says it is restricted is, to all but the owner.
 */
export async function restriction(path: string, wellKnown: FeedPathEntry[], read: (path: string) => Promise<string | undefined>) {
  const feedPath = accessOwner(path, wellKnown)
  if (!feedPath) return
  const text = await read(feedPath)
  const domains = readersOfText(text) ?? (path != feedPath && !decides(text) && readersOfText(await read(path)) ? [] : undefined)
  return domains && { feedPath, domains }
}

/**
 * Whether the members' comments in the feed file `text` are published without review: in a restricted feed, unless its
 * `_access` says `"autoApprove": false` (Restricted Feeds).
 */
export function autoApproves(text: string | undefined): boolean {
  const a = parseJsonFeed(text)?._access
  return isObject(a) && a.level == 'restricted' && (a.autoApprove ?? true) === true
}

/** Marks an archive or a comment feed as restricted, or removes the mark. Returns whether it changed. */
export function markAccess(doc: JsonObject, restricted: boolean): boolean {
  const { _access: old, items } = doc
  if (restricted ? isObject(old) && old.level === 'restricted' && Object.keys(old).length == 1 : old === undefined) return false
  delete doc._access
  if (restricted) {
    // Before the items, where people see it.
    delete doc.items
    doc._access = { level: 'restricted' }
    if (items !== undefined) doc.items = items
  }
  return true
}

/**
 * Before a PUT makes a new feed file at `path` (`storedText`: what is there, if anything): the archives of a restricted
 * feed whose feed file was lost must not become public with it, unless the app says so. Throws 409.
 */
export async function checkRemains(path: string, body: unknown, kept: boolean, storedText: string | undefined, read: (path: string) => Promise<string | undefined>) {
  if (decides(storedText) || kept && isObject(body) && '_access' in body) return
  if (readersOfText(await read(archivePath(path, 0))))
    throw new FeedError(409, 'access_missing', `There are archives of a restricted feed at ${path}. Send _access and _pups along, with "level": "public" to open them (Restricted Feeds).`)
}

/** The marks of a feed's archives and comment feeds that have yet to follow the feed file: those after the path `after`. */
export interface AccessSync {
  restricted: boolean
  after: string
}

/**
 * Brings the marks of at most `limit` of a feed's `files` (feedFiles()) up to date, comment feeds first. `write` stores
 * a changed file, which had the text `old`. Goes only up to the first directory that wasn't listed (ListFiles). Returns
 * what is left to do, or undefined.
 */
export async function syncAccess(job: AccessSync, files: string[], limit: number, read: (path: string) => Promise<string | undefined>,
  write: (path: string, text: string, old: string) => Promise<unknown>): Promise<AccessSync | undefined> {
  const rest = files.filter(p => p > job.after).sort()
  const unlisted = rest.findIndex(p => p.endsWith('/'))
  const now = rest.slice(0, unlisted < 0 ? limit : Math.min(limit, unlisted))
  for (let i = 0; i < now.length; i += 6)
    await Promise.all(now.slice(i, i + 6).map(async p => {
      const old = await read(p), doc = parseJsonFeed(old)
      if (doc && markAccess(doc, job.restricted)) await write(p, JSON.stringify(doc, null, 4), old!)
    }))
  if (now.length < rest.length) return { ...job, after: now.length == unlisted ? rest[unlisted]! : now.at(-1)! }
}

/** A link of host-meta.json, as far as this needs it. */
interface AccessLink { href?: unknown; properties?: Record<string, unknown>; [k: string]: unknown }

/** Sets or removes the access of a link to one of the owner's feeds. Returns whether the link changed. */
export function setLinkAccess(link: AccessLink, restricted: boolean): boolean {
  const { [ACCESS_PROP]: old, ...rest } = isObject(link.properties) ? link.properties as Record<string, unknown> : {}
  if (old === (restricted ? 'restricted' : undefined)) return false
  link.properties = { ...rest, ...restricted && { [ACCESS_PROP]: 'restricted' } }
  if (!Object.keys(link.properties).length) delete link.properties
  return true
}
