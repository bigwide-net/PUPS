/**
 * The owner's feeds, kept by the server (PUPS Feeds "Kept feeds"); a port of pups-php's lib/archive.php. Apps write a
 * feed file with PUT, or send single items with POST; the server keeps the archives of JSON Feed Archives. It gives new
 * items their index and post URL, puts every item into exactly one archive, starts a new archive when the newest is
 * full, applies edits and deletes in the item's archive, and writes the feed file with copies of the newest items. Apps
 * never write archives.
 *
 * If the feed's `_submissions` names the server's comment endpoint, the server also keeps the posts'
 * `_source.comments` (JSON Feed Source): the comment feed and the counts that comments.ts writes; and their
 * `_reactions` (Reactions), the counts of their reactions, which apps can't set. In every kept feed, the server keeps
 * the posts' `_shares` (Sharing and Linking), the counts of the shares that the built-in receiver verified (shares.ts).
 *
 * Only feed files with `"_pups": { "pupsControlled": true }` are kept; others are ordinary files. Documents stay plain
 * JSON values, so that fields the server doesn't know survive unchanged.
 *
 * The package does no I/O of its own: the server reads files through a FeedHost, writes what commit() returns, and
 * does both under its lock.
 */

import { isSingleLine, itemProblem } from './chars'
import { REACTIONS_DIR, reactionsPath, setReactions } from './reactions'
import { type ShareCount, SHARES_DIR, sharesPath, setShares } from './shares'

export const FEED_REL = 'https://bigwide.net/ns/feed'
export const FEED_SPEC = 'https://github.com/bigwide-net/RFCs/blob/main/PUPS/PUPS-Feeds.md'
export const ARCHIVE_SPEC = 'https://github.com/bigwide-net/RFCs/blob/main/Feed-Extensions/JSON-Feed-Archives.md'
export const POST_URL_TEMPLATE_PROP = 'https://bigwide.net/ns/post-url-template'
const MENTIONS_SPEC = 'https://github.com/bigwide-net/RFCs/blob/main/Interactions/Mentions.md'
export const SOURCE_SPEC = 'https://github.com/bigwide-net/RFCs/blob/main/Feed-Extensions/JSON-Feed-Source.md'
const JSON_FEED_VERSION = 'https://jsonfeed.org/version/1.1'
/** Items in the feed file (PUPS Feeds "Feed size"). */
export const FEED_ITEMS = 30
/** Items in an archive of a new feed (PUPS Feeds "Archives"). */
export const ARCHIVE_SIZE = 20
const FEED_NAME = '[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?'
const MAX_ITEM_ID = 200
const FEED_COMMENT = `This feed is kept by a Personal Upload Server (PUPS), following ${FEED_SPEC}. ` +
  'It contains the newest items; all items are in the archives, starting with the one at _archive.archive_url.'
/** Top-level fields of the feed file that the server sets, not the apps. */
const MANAGED_FIELDS = ['version', 'home_page_url', 'feed_url', 'user_comment', 'next_url', 'items', '_archive', 'hubs', '_mentions']
/** Names in `/feed/` that belong to the main feed, so no named feed can have them (PUPS Feeds "Named feeds"). */
export const RESERVED_FEED_NAMES = ['images', 'media', 'comments']

import { checkAccess, checkRemains, markAccess, readersOf, readersOfText } from './access'
import { feedHubs } from './websub'

export type Json = null | boolean | number | string | Json[] | JsonObject
export interface JsonObject { [key: string]: Json }
type Item = JsonObject

/** An error with an HTTP status and a PUPS error code; the server answers with it. */
export class FeedError extends Error {
  constructor(public status: number, public code: string, message: string, public headers: Record<string, string> = {}) {
    super(message)
  }
}

/** What a kept feed needs from the server. */
export interface FeedHost {
  /** The owner's identity, `https://tim.example.com/`: the `home_page_url` of feeds and archives. */
  me: string
  /** The public URL of a storage path. */
  publicUrl(path: string): string
  /** The storage path of a public URL, or undefined. */
  pathFromPublicUrl(url: string): string | undefined
  /** A stored file as text, or undefined if it doesn't exist. */
  read(path: string): Promise<string | undefined>
  /** The value of the post URL template property in the stored host-meta.json, if any (PUPS "Post URLs"). */
  postUrlTemplate(): Promise<unknown>
  /** ms since the epoch. */
  now(): number
  /**
   * The built-in receiver's comment endpoint, if it takes comments (PUPS "Built-in receiver"). Posts of feeds whose
   * `_submissions.url` names it get their `_source.comments` from the server.
   */
  commentEndpoint?: string
  /**
   * The content encryption algorithms that the comment endpoint can decrypt (Encrypted Submissions). Feeds whose
   * comments go there get them as `_submissions.encryption`, whatever an app wrote; without any, they get none.
   */
  encryption?: string[]
  /** The server's WebSub hub, while it is on (websub.ts): feed files get it as their `hubs`. */
  hub?: string
  /** The built-in receiver's mention endpoint, if it takes mentions (Mentions "In the feed"): feed files get it as their `_mentions`. */
  mentionEndpoint?: string
}

/** A declared well-known path, as far as kept feeds care. */
export interface FeedPathEntry {
  path: string
  rels: string[]
}

const isObject = (v: unknown): v is JsonObject => typeof v == 'object' && v != null && !Array.isArray(v)

const b64url = (bytes: Uint8Array) => btoa(String.fromCharCode(...bytes)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
/** A new item id: `p-` and 16 random URL-safe characters. */
export const newItemId = () => 'p-' + b64url(crypto.getRandomValues(new Uint8Array(12)))

/** Percent-encodes like PHP's rawurlencode() (RFC 3986). */
const rawurlencode = (s: string) => encodeURIComponent(s).replace(/[!'()*]/g, c => '%' + c.charCodeAt(0).toString(16).toUpperCase())

/**
 * Whether `path` is a feed file (PUPS Feeds "Feeds and their files"): a declared file with the feed relation, such as
 * /feed.json, or `<name>.json` directly in a declared directory with it.
 */
export function isFeedPath(path: string, wellKnown: FeedPathEntry[]): boolean {
  for (const e of wellKnown) {
    if (!e.rels.includes(FEED_REL)) continue
    if (e.path == path && path.endsWith('.json')) return true
    const m = e.path.endsWith('/') && path.startsWith(e.path) ? new RegExp(`^(${FEED_NAME})\\.json$`).exec(path.slice(e.path.length)) : null
    if (m && !RESERVED_FEED_NAMES.includes(m[1]!)) return true
  }
  return false
}

/** The feed file that `path` is an archive of (`/feed/feed.000002.json` → `/feed.json`), or undefined. */
export function archiveOwner(path: string, wellKnown: FeedPathEntry[]): string | undefined {
  const m = /^(\/.+)\/feed\.\d{6,}\.json$/.exec(path)
  return m && isFeedPath(`${m[1]}.json`, wellKnown) ? `${m[1]}.json` : undefined
}

/**
 * The feed file whose archives or comment feeds `path` belongs to, if it were kept (`/feed/feed.000002.json`,
 * `/feed/comments/47.json` → `/feed.json`), or undefined. Only the server writes these.
 */
export function keptFileOwner(path: string, wellKnown: FeedPathEntry[]): string | undefined {
  const m = /^(\/.+?)\/comments\/.+$/.exec(path)
  return archiveOwner(path, wellKnown) ?? (m && isFeedPath(`${m[1]}.json`, wellKnown) ? `${m[1]}.json` : undefined)
}

/** The ids of comments that the server publishes, and that name the files of their replies. */
export const COMMENT_ID = /^[A-Za-z0-9_-]{1,64}$/

/**
 * A comment feed (PUPS Feeds "Publishing comments"): with the post's `index` alone, that of the post,
 * `<feed dir>/comments/<index>.json`, e.g. /feed/comments/47.json; with a comment's id, the replies to that comment, on
 * any level, `<feed dir>/comments/<index>/<comment id>.json`.
 */
export function commentFeedPath(feedPath: string, index: number, commentId?: string): string {
  if (commentId != undefined && !COMMENT_ID.test(commentId)) throw new Error(`Not a comment id: ${commentId}`)
  return `${feedPath.slice(0, -5)}/comments/${index}${commentId == undefined ? '' : `/${commentId}`}.json`
}

/** The parts of a comment feed's path, if `path` is one of a feed file (see commentFeedPath()). */
export function commentFeedParts(path: string, wellKnown: FeedPathEntry[]): { feedPath: string; index: number; commentId?: string } | undefined {
  const m = /^(\/.+?)\/comments\/(\d{1,9})(?:\/([A-Za-z0-9_-]{1,64}))?\.json$/.exec(path)
  return m && isFeedPath(`${m[1]}.json`, wellKnown) ? { feedPath: `${m[1]}.json`, index: Number(m[2]), ...m[3] && { commentId: m[3] } } : undefined
}

/** The comment feeds of the replies to the comments `ids` of a post, on all levels, as far as they exist. */
export async function replyFeeds(host: FeedHost, feedPath: string, index: number, ids: string[], depth = 0): Promise<string[]> {
  const out: string[] = []
  if (depth > 10) return out
  for (const id of ids.filter(id => COMMENT_ID.test(id))) {
    const path = commentFeedPath(feedPath, index, id)
    const doc = parseJsonFeed(await host.read(path))
    if (!doc) continue
    out.push(...await replyFeeds(host, feedPath, index, (doc.items as JsonObject[]).map(itemId).filter(i => i != undefined) as string[], depth + 1), path)
  }
  return out
}

export const archivePath = (feedPath: string, n: number) => `${feedPath.slice(0, -5)}/feed.${String(n).padStart(6, '0')}.json`

/**
 * JSON.parse without `__proto__` keys: assigning such a key (`doc[k] = v`) would set an object's prototype instead of a
 * field, so a document could slip fields past the checks of the fields it may set.
 */
export const parseJson = (text: string): unknown => JSON.parse(text, (k, v) => k == '__proto__' ? undefined : v)

/** A JSON Feed, or undefined if `text` isn't one. */
export function parseJsonFeed(text: string | undefined): JsonObject | undefined {
  if (text == undefined) return
  let doc: unknown
  try {
    doc = parseJson(text)
  } catch {
    return
  }
  return isObject(doc) && typeof doc.version == 'string' && doc.version.startsWith('https://jsonfeed.org/version/1') && Array.isArray(doc.items)
    ? doc : undefined
}

/** Whether a document carries the marker of PUPS Feeds. */
export const isKept = (doc: unknown) => isObject(doc) && isObject(doc._pups) && doc._pups.pupsControlled === true

/** Whether a feed file's text is a kept feed. */
export const isKeptText = (text: string | undefined) => isKept(parseJsonFeed(text))

export function itemIndex(item: unknown): number | undefined {
  const i = isObject(item) && isObject(item._archive) ? item._archive.index : undefined
  return Number.isInteger(i) && (i as number) >= 0 ? i as number : undefined
}

export function itemId(item: unknown): string | undefined {
  const id = isObject(item) ? item.id : undefined
  return typeof id == 'string' || Number.isInteger(id) ? String(id) : undefined
}

function setIndex(item: Item, index: number | undefined) {
  const archive: JsonObject = isObject(item._archive) ? item._archive : {}
  if (index == undefined) delete archive.index
  else archive.index = index
  if (Object.keys(archive).length) item._archive = archive
  else delete item._archive
}

/** An item's `_source.comments` (JSON Feed Source), if it has a valid `count`. */
export function commentsOf(item: JsonObject): JsonObject | undefined {
  const c = isObject(item._source) ? item._source.comments : undefined
  return isObject(c) && Number.isInteger(c.count) && (c.count as number) >= 0 ? c : undefined
}

/** Sets or removes an item's `_source.comments`; `_source` goes when nothing else is left in it. */
export function setComments(item: JsonObject, comments: JsonObject | undefined) {
  let source: JsonObject = isObject(item._source) ? item._source : { about: SOURCE_SPEC }
  if (comments) {
    source = { about: SOURCE_SPEC, ...source }
    source.comments = comments
  } else delete source.comments
  if (Object.keys(source).some(k => k != 'about')) item._source = source
  else delete item._source
}

/** Whether an item accepts comments, as far as it says (Feed Submissions `_commenting`, default true). */
export const allowsComments = (item: JsonObject) => !(isObject(item._commenting) && item._commenting.allowComments === false)

/** A JSON value with the keys of every object sorted, for comparing items. */
export function canonical(v: unknown): string {
  const sort = (v: unknown): unknown => Array.isArray(v) ? v.map(sort)
    : isObject(v) ? Object.fromEntries(Object.keys(v).sort().map(k => [k, sort(v[k])])) : v
  return JSON.stringify(sort(v))
}

export const deepCopy = <T>(v: T): T => parseJson(JSON.stringify(v)) as T
const utf8Length = (s: string) => new TextEncoder().encode(s).byteLength

/** An item with an id first: `{ id, ...item }`. */
const withId = (item: Item, id: string): Item => ({ id, ...item })

/** Checks a new or changed item from an app, and gives it an id if it has none. Throws 400. */
export function checkItem(item: unknown): Item {
  if (!isObject(item)) throw new FeedError(400, 'invalid_request', 'An item must be a JSON object')
  if (item.id == null) item = withId(item, newItemId())
  else if (!isSingleLine(item.id, MAX_ITEM_ID) || !item.id || utf8Length(item.id) > MAX_ITEM_ID)
    throw new FeedError(400, 'invalid_request', `An item id must be a single line of 1 to ${MAX_ITEM_ID} characters without control or invisible characters`)
  const it = item as Item
  if (typeof it.content_html != 'string' && typeof it.content_text != 'string')
    throw new FeedError(400, 'invalid_request', `The item "${it.id}" needs content_html or content_text (JSON Feed)`)
  const problem = itemProblem(it)
  if (problem) throw new FeedError(400, 'invalid_request', `The item "${it.id}": ${problem}`)
  return it
}

export interface PutResult {
  /** The item as stored. */
  item: Item
  /** Its address: the archive's URL and `#id`. */
  address: string
  created: boolean
  changed: boolean
}

export interface Committed {
  /** The files to write, in this order: comment feeds, the changed archives, the oldest first, and the feed file last. */
  files: { path: string; text: string }[]
  /** The files to delete afterwards: empty comment feeds, and those of deleted posts and comments, with all replies. */
  deletes: string[]
  /** The feed file as written. */
  text: string
  /**
   * A feed file to write before everything else, if this change restricts the feed (Restricted Feeds): the old one with
   * the new `_access`, so that no new item is readable for everybody, also if the server stops halfway.
   */
  guard?: string
  /** Whether the feed is restricted now. */
  restricted: boolean
  /** Whether the marks of the other archives and comment feeds must follow (syncAccess()). */
  sync: boolean
}

/**
 * A feed file and its archives while the server changes them, under its lock. Archives are read when needed;
 * commit() returns the changed archives, from the oldest to the newest, and then the feed file (JSON Feed Archives "The
 * archive comes first").
 */
export class KeptFeed {
  /** The feed file's fields. Its items are rebuilt from the archives on commit(). */
  doc: JsonObject
  /** The items of the stored feed file, newest first: where items are looked for first. */
  private window: Item[] = []
  private size = ARCHIVE_SIZE
  /** The number of the newest archive, or undefined for a feed without archives (no item yet). */
  private newest: number | undefined
  /** The index of the next new item (JSON Feed Archives "Indexes"). */
  private next = 0
  /** `next_url` of a handed-over feed without archives: the oldest archive continues it. */
  private oldChain: string | undefined
  private archives = new Map<number, JsonObject | undefined>()
  private changed = new Set<number>()
  private template: string | undefined | false = false
  /** Whether every post's `_source.comments` must be brought up to date on commit(). */
  private refresh = false
  /** Indexes of deleted posts, whose comment feeds go on commit(). */
  private dropped: number[] = []
  /** Whether the archives were marked as restricted when the feed was opened, as far as the newest one tells. */
  private marked = false
  /** Committed.guard, while a change that restricts the feed isn't written. */
  private guard: string | undefined

  private constructor(private host: FeedHost, public path: string, stored: JsonObject | undefined) {
    this.doc = stored ?? { version: JSON_FEED_VERSION, items: [] }
  }

  /** `stored` is the stored feed file, or undefined for a new feed. A feed without archives gets them now. */
  static async open(host: FeedHost, path: string, stored: JsonObject | undefined): Promise<KeptFeed> {
    const f = new KeptFeed(host, path, stored)
    await f.init()
    return f
  }

  private async init() {
    const archive = this.doc._archive
    const url = isObject(archive) ? archive.archive_url : undefined
    const prefix = this.path.slice(0, -5).replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
    const m = typeof url == 'string' ? new RegExp(`^${prefix}/feed\\.(\\d{6,})\\.json$`).exec(this.host.pathFromPublicUrl(url) ?? '') : null
    let newest: JsonObject | undefined
    if (m && isObject(archive)) {
      this.newest = Number(m[1])
      const size = archive.archive_size
      this.size = Number.isInteger(size) && (size as number) > 0 ? size as number : ARCHIVE_SIZE
      this.window = [...this.items(this.doc)]
      newest = await this.archive(this.newest)
      const counter = isObject(newest?._archive) ? newest._archive.next_index : undefined
      this.next = Number.isInteger(counter) && (counter as number) >= 0 ? counter as number
        : this.nextFree([...this.window, ...(newest?.items as Item[] ?? [])])
    } else await this.start()
    this.marked = !!readersOf(newest ?? this.doc)
  }

  /**
   * Starts the archives of a feed that has none (JSON Feed Archives "Starting the archives"): its items get indexes,
   * from the oldest to the newest, and go into archives of 20, the oldest first.
   */
  private async start() {
    const items = [...this.items(this.doc)]
    const counter = isObject(this.doc._archive) ? this.doc._archive.next_index : undefined
    let next = this.nextFree(items, Number.isInteger(counter) ? counter as number : 0)
    for (let i = items.length - 1; i >= 0; i--)
      if (itemIndex(items[i]) == undefined) setIndex(items[i]!, next++)
    this.next = next
    this.window = items
    this.oldChain = typeof this.doc.next_url == 'string' ? this.doc.next_url : undefined
    const oldestFirst = [...items].reverse()
    for (let n = 0; n * this.size < oldestFirst.length; n++)
      await this.create(n, oldestFirst.slice(n * this.size, (n + 1) * this.size).reverse())
    this.refresh = true
  }

  /** The items of a document that are objects with an id. Items without an id get one. */
  private items(doc: JsonObject): Item[] {
    const items = (Array.isArray(doc.items) ? doc.items : []).filter(isObject).map(i => itemId(i) == undefined ? withId(i, newItemId()) : i)
    return doc.items = items
  }

  private nextFree(items: Item[], counter = 0): number {
    for (const item of items) counter = Math.max(counter, (itemIndex(item) ?? -1) + 1)
    return counter
  }

  private archiveUrl = (n: number) => this.host.publicUrl(archivePath(this.path, n))

  /** The item's address: its archive's URL + `#id` (JSON Feed Archives "Items"). */
  address = (n: number, id: string) => `${this.archiveUrl(n)}#${rawurlencode(id)}`

  /** An archive, or undefined if it is missing or isn't a JSON Feed. */
  private async archive(n: number): Promise<JsonObject | undefined> {
    if (!this.archives.has(n)) {
      const doc = parseJsonFeed(await this.host.read(archivePath(this.path, n)))
      if (doc) this.items(doc)
      this.archives.set(n, doc)
    }
    return this.archives.get(n)
  }

  private archiveItems = (n: number) => this.archives.get(n)!.items as Item[]

  /** The newest archive; if the owner deleted it, it is created again. */
  private async newestArchive(): Promise<JsonObject> {
    return await this.archive(this.newest!) ?? await this.create(this.newest!, [])
  }

  /**
   * Creates archive `n` with the feed fields of the feed file (JSON Feed Archives "Feed fields of an archive"), without
   * the fields that describe the live feed.
   */
  private async create(n: number, items: Item[]): Promise<JsonObject> {
    const a: JsonObject = { version: JSON_FEED_VERSION }
    const skip = [...MANAGED_FIELDS, 'author', '_pups', '_submissions', '_access']
    for (const [k, v] of Object.entries(this.doc))
      if (!skip.includes(k)) a[k] = deepCopy(v)
    if (isObject(a._podcast)) delete a._podcast.liveItems
    a.home_page_url = this.host.me
    a.feed_url = this.archiveUrl(n)
    a.user_comment = `This is an archive of ${this.host.publicUrl(this.path)}, kept by a Personal Upload Server (PUPS) following ${FEED_SPEC}. ` +
      'New items appear in the feed at _archive.updates_url, older ones are in the archive at next_url.'
    const next = n ? this.archiveUrl(n - 1) : this.oldChain
    if (next != undefined) a.next_url = next
    a._pups = { about: FEED_SPEC, pupsControlled: true }
    a._archive = {}
    a.items = items
    // Only the newest archive holds the counter: the one before loses it on commit().
    if (this.newest != undefined && n > this.newest && await this.archive(this.newest)) this.changed.add(this.newest)
    this.newest = Math.max(this.newest ?? n, n)
    this.changed.add(n)
    this.archives.set(n, a)
    return a
  }

  /** The lowest and highest index in archive `n`, or undefined if it holds none. */
  private async bounds(n: number): Promise<[number, number] | undefined> {
    const indexes = ((await this.archive(n))?.items as Item[] ?? []).map(itemIndex).filter(i => i != undefined) as number[]
    return indexes.length ? [Math.min(...indexes), Math.max(...indexes)] : undefined
  }

  /** The position of the item `id` in archive `n`; with `index`, only if it has that index; without `id`, the item with `index`. */
  private async position(n: number, id: string | undefined, index?: number): Promise<number | undefined> {
    const p = ((await this.archive(n))?.items as Item[] ?? [])
      .findIndex(item => (id == undefined || itemId(item) == id) && (index == undefined || itemIndex(item) == index))
    return p < 0 ? undefined : p
  }

  /**
   * Finds an item: with its index as JSON Feed Archives "Finding an item by index" describes, else in the feed file and
   * the newest archive, and with `everywhere` in all archives. Without `id`, the item with `index`. Returns [archive
   * number, position].
   */
  async find(id: string | undefined, index: number | undefined, everywhere = false): Promise<[number, number] | undefined> {
    if (this.newest == undefined || id == undefined && index == undefined) return
    if (index == undefined)
      for (const item of this.window)
        if (itemId(item) == id && (index = itemIndex(item)) != undefined) break
    if (index != undefined) {
      const start = Math.min(this.newest, Math.floor(index / this.size))
      for (let n = start; n >= 0; n--) {
        const p = await this.position(n, id, index)
        if (p != undefined) return [n, p]
        if (((await this.bounds(n))?.[1] ?? Infinity) < index) break
      }
      for (let n = start + 1; n <= this.newest; n++) {
        const p = await this.position(n, id, index)
        if (p != undefined) return [n, p]
        if (((await this.bounds(n))?.[0] ?? -1) > index) break
      }
      return
    }
    for (let n = this.newest; n >= (everywhere ? 0 : this.newest); n--) {
      const p = await this.position(n, id)
      if (p != undefined) return [n, p]
    }
  }

  /** The post URL template from host-meta.json (PUPS "Post URLs"), or undefined. */
  private async postUrlTemplate(): Promise<string | undefined> {
    if (this.template === false) {
      let t: unknown
      try {
        t = await this.host.postUrlTemplate()
      } catch {
        t = undefined
      }
      this.template = typeof t == 'string' && t.startsWith('https://') && /\{(index|id)\}/.test(t) ? t : undefined
    }
    return this.template
  }

  /** Gives an item without `url` the URL of its page (PUPS Feeds "Post URLs"). */
  private async withPostUrl(item: Item) {
    const index = itemIndex(item)
    if (typeof item.url == 'string' && item.url || index == undefined) return
    const t = await this.postUrlTemplate()
    if (!t) return
    const vars: Record<string, string> = { feed: this.path.slice(1, -5), index: String(index), id: rawurlencode(itemId(item)!) }
    item.url = t.replace(/\{(feed|index|id)\}/g, (_, k: string) => vars[k]!)
  }

  /** Whether the server keeps the posts' `_source.comments`: `_submissions` names its comment endpoint. */
  private ownsComments(): boolean {
    const s = this.doc._submissions
    return !!this.host.commentEndpoint && isObject(s) && s.url === this.host.commentEndpoint
  }

  /** Whether the feed accepts comments at this server: it has a comments policy. */
  private commentsOpen(): boolean {
    const s = this.doc._submissions
    return this.ownsComments() && isObject(s) && isObject(s.policies) && isObject(s.policies.comments)
  }

  /**
   * Sets an item's `_source.comments` as the server keeps it: the comment feed and counts of `old`, the stored item,
   * if it has comments; else `{count: 0, total: 0}` while the post accepts comments, and nothing otherwise. Unless
   * `always`, only in a feed whose comments the server keeps; elsewhere the item keeps what the app sent.
   */
  private withComments(item: Item, old: Item | undefined, always = false) {
    if (!always && !this.ownsComments()) return
    const c = old && commentsOf(old)
    setComments(item, c && c.count ? deepCopy(c) : this.commentsOpen() && allowsComments(item) ? { count: 0, total: 0 } : undefined)
  }

  /**
   * Gives an item the `_reactions` of `old`, the stored item, in a feed whose comments the server keeps: they are the
   * server's (Reactions), and what the app sent is ignored. Elsewhere the item keeps what the app sent.
   */
  private withReactions(item: Item, old: Item | undefined) {
    if (!this.ownsComments()) return
    setReactions(item, old && isObject(old._reactions) ? deepCopy(old._reactions) : undefined)
  }

  /**
   * Gives an item the `_shares` of `old`, the stored item, in every kept feed: they are the server's (Sharing and
   * Linking), and what the app sent is ignored.
   */
  private withShares(item: Item, old: Item | undefined) {
    setShares(item, old && isObject(old._shares) ? deepCopy(old._shares) : undefined)
  }

  /** Brings every post's `_source.comments` up to date, e.g. after the feed was opened for comments. */
  private async refreshComments() {
    for (let n = 0; n <= (this.newest ?? -1); n++)
      for (const item of (await this.archive(n))?.items as Item[] ?? []) {
        const before = canonical(item)
        this.withComments(item, deepCopy(item), true)
        if (canonical(item) != before) this.changed.add(n)
      }
  }

  /** An item by its id or its index, in any archive, and its address. */
  async get(id: string | undefined, index?: number): Promise<{ item: Item; address: string } | undefined> {
    const at = await this.find(id, index, true)
    const item = at && this.archiveItems(at[0])[at[1]]!
    return item && { item, address: this.address(at[0], itemId(item)!) }
  }

  /**
   * Sets a post's comment feed and counts (JSON Feed Source `_source.comments`) after a comment was published or
   * removed. The post isn't modified otherwise and gets no `date_modified`. False if there is no such post.
   */
  async setCommentCounts(id: string, feedUrl: string, count: number, total: number): Promise<boolean> {
    const at = await this.find(id, undefined, true)
    if (!at) return false
    const item = this.archiveItems(at[0])[at[1]]!
    const before = canonical(item)
    if (count) setComments(item, { feedUrl, count, total })
    else this.withComments(item, undefined, true)
    if (canonical(item) != before) this.changed.add(at[0])
    return true
  }

  /**
   * Sets a post's `_reactions` (Reactions) after its reactions changed. The post isn't modified otherwise and gets no
   * `date_modified`. False if there is no such post.
   */
  async setReactionCounts(id: string, counts: JsonObject | undefined): Promise<boolean> {
    const at = await this.find(id, undefined, true)
    if (!at) return false
    const item = this.archiveItems(at[0])[at[1]]!
    const before = canonical(item)
    setReactions(item, counts)
    if (canonical(item) != before) this.changed.add(at[0])
    return true
  }

  /**
   * Sets a post's `_shares` (Sharing and Linking) after its shares changed: `{count}` with a count, none without. The
   * post isn't modified otherwise and gets no `date_modified`. False if there is no such post.
   */
  async setShareCounts(id: string, count: ShareCount | undefined): Promise<boolean> {
    const at = await this.find(id, undefined, true)
    if (!at) return false
    const item = this.archiveItems(at[0])[at[1]]!
    const before = canonical(item)
    setShares(item, count ? { count } : undefined)
    if (canonical(item) != before) this.changed.add(at[0])
    return true
  }

  private nowIso = () => new Date(this.host.now()).toISOString().slice(0, 19) + 'Z'

  /**
   * Adds an item, or replaces the one it names: by `_archive.index`, or by id if the feed file or the newest archive
   * has it (a repeated request). An item with an index that no item has any more is refused with `missing` (404 or
   * 409).
   */
  async put(input: unknown, missing = 404): Promise<PutResult> {
    const item = checkItem(input)
    const id = itemId(item)!
    const index = itemIndex(item)
    const at = await this.find(id, index)
    if (!at && index != undefined)
      throw new FeedError(missing, missing == 404 ? 'not_found' : 'conflict', `The feed has no item "${id}" with the index ${index}; it may have been deleted`)
    if (at) {
      const changed = await this.replace(at[0], at[1], item)
      return { item: this.archiveItems(at[0])[at[1]]!, address: this.address(at[0], id), created: false, changed }
    }
    if (typeof item.date_published != 'string') item.date_published = this.nowIso()
    setIndex(item, this.next++)
    await this.withPostUrl(item)
    this.withComments(item, undefined)
    this.withReactions(item, undefined)
    this.withShares(item, undefined)
    if (this.newest != undefined && ((await this.newestArchive()).items as Item[]).length < this.size) {
      this.archiveItems(this.newest).unshift(item)
      this.changed.add(this.newest)
    } else await this.create(this.newest == undefined ? 0 : this.newest + 1, [item])
    return { item, address: this.address(this.newest!, id), created: true, changed: true }
  }

  /**
   * Replaces the item at a position with `item`, which keeps the old index and, if it has none, the old
   * `date_published`. Sets `date_modified` unless the app changed it. Returns whether the item changed.
   */
  private async replace(n: number, p: number, item: Item): Promise<boolean> {
    const old = this.archiveItems(n)[p]!
    item.id = old.id!
    setIndex(item, itemIndex(old))
    if (typeof old.date_published == 'string' && typeof item.date_published != 'string') item.date_published = old.date_published
    await this.withPostUrl(item)
    this.withComments(item, old)
    this.withReactions(item, old)
    this.withShares(item, old)
    const probe = { ...item }
    if (probe.date_modified == undefined && old.date_modified != undefined) probe.date_modified = old.date_modified
    if (canonical(probe) == canonical(old)) return false
    if ((item.date_modified ?? null) === (old.date_modified ?? null)) item.date_modified = this.nowIso()
    this.archiveItems(n)[p] = item
    this.changed.add(n)
    return true
  }

  /** Deletes an item, found by its index or, without one, in all archives. Undefined if there is no such item. */
  async delete(id: string, index: number | undefined): Promise<{ item: Item; address: string } | undefined> {
    const at = await this.find(id, index, true)
    if (!at) return
    const [item] = this.archiveItems(at[0]).splice(at[1], 1)
    this.changed.add(at[0])
    const i = itemIndex(item)
    if (i != undefined) this.dropped.push(i)
    return { item: item!, address: this.address(at[0], id) }
  }

  /** Replaces the owner's fields of the feed file with those of `body` (PUPS Feeds "Fields"). */
  setFields(body: JsonObject) {
    const doc: JsonObject = {}
    for (const [k, v] of Object.entries(body))
      if (!MANAGED_FIELDS.includes(k) && k != '__proto__') doc[k] = v
    for (const k of ['_archive', 'next_url'])
      if (this.doc[k] != undefined) doc[k] = this.doc[k]!
    this.doc = doc
  }

  /** Applies a feed file that an app PUT: its items are compared with those of the stored feed file. */
  async apply(body: JsonObject) {
    if (!Array.isArray(body.items)) throw new FeedError(400, 'invalid_request', 'items must be an array')
    const before = new Map(this.window.map(item => [itemId(item)!, item]))
    const seen = new Set<string>()
    const put: Json[] = []
    for (const item of body.items) {
      const id = itemId(item)
      if (id != undefined && seen.has(id)) throw new FeedError(400, 'invalid_request', `Two items have the id "${id}"`)
      if (id != undefined) seen.add(id)
      if (id == undefined || !before.has(id) || canonical(item) != canonical(before.get(id))) put.push(item)
    }
    const comments = () => `${this.ownsComments()} ${this.commentsOpen()}`
    const was = comments()
    if (readersOf(body) && !readersOf(this.doc))
      this.guard = JSON.stringify({ ...this.doc, _pups: this.doc._pups ?? body._pups, _access: body._access }, null, 4)
    this.setFields(body)
    if (comments() != was) this.refresh = true
    // Items the app removed from the feed file are deleted.
    for (const [id, item] of before)
      if (!seen.has(id)) await this.delete(id, itemIndex(item))
    // The oldest first, so that new items get their indexes in the order of the feed.
    for (const item of put.reverse()) await this.put(item, 409)
  }

  /** The feed file as it is written: the fixed fields, the archive fields, and the newest items. */
  private async feedFile(): Promise<JsonObject> {
    const d: JsonObject = { version: JSON_FEED_VERSION }
    for (const [k, v] of Object.entries(this.doc))
      if (!['version', 'items', 'author', 'next_url', '_archive', 'hubs', '_mentions'].includes(k)) d[k] = v
    if (isObject(this.doc.author) && d.authors == undefined) d.authors = [this.doc.author]
    // A restricted feed is no topic of the hub (Restricted Feeds "WebSub").
    if (this.host.hub && !readersOf(this.doc)) d.hubs = feedHubs(this.host.hub)
    if (this.host.mentionEndpoint) d._mentions = { about: MENTIONS_SPEC, url: this.host.mentionEndpoint }
    // Whether the comments that come here may be encrypted (Encrypted Submissions): only the server knows.
    if (this.ownsComments()) {
      const { encryption: _, ...s } = d._submissions as JsonObject
      d._submissions = { ...s, ...this.host.encryption?.length && { encryption: this.host.encryption } }
    }
    d.home_page_url = this.host.me
    d.feed_url = this.host.publicUrl(this.path)
    d.user_comment = FEED_COMMENT
    const pups: JsonObject = { about: FEED_SPEC }
    if (isObject(d._pups))
      for (const [k, v] of Object.entries(d._pups)) if (k != 'about') pups[k] = v
    if (!('pupsControlled' in pups)) pups.pupsControlled = true
    d._pups = pups
    const archive: JsonObject = isObject(this.doc._archive) ? { ...this.doc._archive } : {}
    delete archive.updates_url
    delete archive.number
    delete archive.next_index
    const items: Item[] = []
    if (this.newest == undefined) {
      if (this.oldChain != undefined) d.next_url = this.oldChain
      if (this.next) archive.next_index = this.next
    } else {
      archive.archive_url = this.archiveUrl(this.newest)
      archive.archive_template = this.archiveUrl(0).replace('000000.json', '{number}.json')
      archive.archive_size = this.size
      for (let n = this.newest; n >= 0 && items.length < FEED_ITEMS; n--)
        for (const item of (await this.archive(n))?.items as Item[] ?? [])
          if (items.length < FEED_ITEMS) items.push(item)
    }
    if (Object.keys(archive).length) d._archive = withAbout(ARCHIVE_SPEC, archive)
    d.items = items
    return d
  }

  /**
   * An archive on this server that the feed, or what an app sent for it, links to, but that isn't one of the feed's own:
   * the server couldn't restrict it (Restricted Feeds). Undefined if there is none.
   */
  async foreignArchive(body: JsonObject): Promise<string | undefined> {
    const own = this.host.publicUrl(this.path), dir = `${this.path.slice(0, -5)}/`
    for (const doc of [body, this.doc, await this.archive(0)])
      for (const link of [doc?.next_url, isObject(doc?._archive) ? doc._archive.archive_url : undefined]) {
        if (typeof link != 'string' || !URL.canParse(link, own)) continue
        const url = new URL(link, own)
        url.hash = ''
        const path = this.host.pathFromPublicUrl(url.href)
        if (path == undefined ? url.host == new URL(own).host : !(path.startsWith(dir) && /^feed\.\d{6,}\.json$/.test(path.slice(dir.length))) && await this.host.read(path) != undefined)
          return url.href
      }
  }

  /** The changed archives, from the oldest to the newest, and then the feed file: the server writes them in this order. */
  async commit(): Promise<Committed> {
    if (this.refresh) await this.refreshComments()
    this.refresh = false
    const files: { path: string; text: string }[] = []
    const updates = this.host.publicUrl(this.path), restricted = !!readersOf(this.doc)
    for (const n of [...this.changed].sort((a, b) => a - b)) {
      const a = this.archives.get(n)!
      const fields: JsonObject = isObject(a._archive) ? { ...a._archive } : {}
      delete fields.next_index
      const archive: JsonObject = { about: ARCHIVE_SPEC, updates_url: updates, number: n }
      for (const [k, v] of Object.entries(fields)) if (!(k in archive)) archive[k] = v
      if (n == this.newest) archive.next_index = this.next
      a._archive = archive
      markAccess(a, restricted)
      files.push({ path: archivePath(this.path, n), text: JSON.stringify(a, null, 4) })
    }
    const text = JSON.stringify(await this.feedFile(), null, 4)
    files.push({ path: this.path, text })
    this.changed.clear()
    // A deleted post's comments go with it, and the replies to them, the reactions to all of them, and its shares.
    const deletes: string[] = []
    for (const index of this.dropped) {
      const top = commentFeedPath(this.path, index)
      const ids = (parseJsonFeed(await this.host.read(top))?.items as Item[] ?? []).map(itemId).filter(i => i != undefined) as string[]
      deletes.push(...await replyFeeds(this.host, this.path, index, ids), top)
      for (const path of [reactionsPath(this.path, index), sharesPath(this.path, index)])
        if (await this.host.read(path) != undefined) deletes.push(path)
    }
    this.dropped = []
    const guard = files.length > 1 ? this.guard : undefined, sync = this.marked != restricted
    this.marked = restricted
    this.guard = undefined
    return { files, deletes, text, restricted, sync, ...guard && { guard } }
  }
}

/** `{ about, ...fields }` without a second `about`. */
function withAbout(about: string, fields: JsonObject): JsonObject {
  const out: JsonObject = { about }
  for (const [k, v] of Object.entries(fields)) if (k != 'about') out[k] = v
  return out
}

// --- The requests of PUPS Feeds ---------------------------------------------------------------------

/**
 * PUT of a kept feed file (PUPS Feeds "Writing the feed file"), after the server checked the preconditions, under its
 * lock: applies the body to the stored feed file (if any) and its archives.
 */
export async function putKeptFeed(host: FeedHost, path: string, text: string, storedText: string | undefined): Promise<Committed> {
  const body = parseJsonFeed(text)
  if (!body) throw new FeedError(400, 'invalid_request', 'A feed file with the _pups marker must be a JSON Feed (PUPS Feeds)')
  checkAccess(body, true, storedText)
  if (readersOf(body) && !host.publicUrl(path).startsWith(host.me))
    throw new FeedError(409, 'access_unsupported', `This server can't restrict ${path}: its public URL is not on ${host.me} (Restricted Feeds)`)
  await checkRemains(path, body, true, storedText, host.read)
  const feed = await KeptFeed.open(host, path, parseJsonFeed(storedText))
  const foreign = readersOf(body) && !readersOfText(storedText) && await feed.foreignArchive(body)
  if (foreign)
    throw new FeedError(409, 'access_unsupported', `The feed links to ${foreign}, an archive that this server didn't make and can't restrict. Move its items to the feed and delete it first (Restricted Feeds).`)
  await feed.apply(body)
  return feed.commit()
}

/**
 * Writes a kept feed file again without changing its items, e.g. after the hub was turned on or off, so that its
 * `hubs` follow, or after an update, for its `_submissions.encryption`. Undefined if it isn't kept or wouldn't change.
 */
export async function rewriteKeptFeed(host: FeedHost, path: string, storedText: string | undefined): Promise<Committed | undefined> {
  const stored = parseJsonFeed(storedText)
  if (!stored || !isKept(stored)) return
  const c = await (await KeptFeed.open(host, path, stored)).commit()
  return c.text == storedText ? undefined : c
}

/**
 * The files directly in a directory (a path with a trailing `/`), with `deep` also those below. Directories below that
 * a server didn't list, to limit its requests, are in the result with a trailing `/`.
 */
export type ListFiles = (dir: string, deep?: boolean) => Promise<string[]>

/** The files in `dir` that belong to one feed. The directories of the main feed also hold those of the named feeds. */
const ownFiles = async (list: ListFiles, dir: string, name: RegExp) => (await list(dir)).filter(p => p.startsWith(dir) && name.test(p.slice(dir.length)))

/** The archives and comment feeds of a feed file. */
export const feedFiles = async (path: string, list: ListFiles) => {
  const dir = `${path.slice(0, -5)}/`
  return (await Promise.all([ownFiles(list, dir, /^feed\.\d{6,}\.json$/), list(`${dir}comments/`, true)])).flat()
}

/**
 * What a restricted feed file takes along when it is deleted (Restricted Feeds): its archives, its comment feeds, and
 * what the server stored about reactions and shares. Without the feed file, nobody but the owner could read them.
 * Undefined if the feed isn't restricted.
 */
export async function restrictedFeedFiles(path: string, storedText: string | undefined, list: ListFiles): Promise<string[] | undefined> {
  if (!readersOfText(storedText)) return
  const dir = `${path.slice(0, -5)}/`
  return (await Promise.all([
    feedFiles(path, list), ownFiles(list, REACTIONS_DIR + dir, /^\d+\.json$/), ownFiles(list, SHARES_DIR + dir, /^\d+\.json$/),
  ])).flat()
}

/** Checks the body of a POST to a feed file (PUPS Feeds "Posting items") and returns the item. Throws 415 and 400. */
export function readItem(contentType: string | null, text: string): JsonObject {
  const type = (contentType ?? '').split(';')[0]!.trim().toLowerCase()
  if (type != 'application/json' && type != 'application/feed+json') throw new FeedError(415, 'unsupported_type', 'An item is sent as application/json')
  let item: unknown
  try {
    item = parseJson(text)
  } catch {
    item = undefined
  }
  if (!isObject(item)) throw new FeedError(400, 'invalid_request', 'The body must be a JSON Feed item')
  return item
}

export interface PostResult {
  status: number
  body: JsonObject
  headers: Record<string, string>
  /** What to write, if anything changed. */
  committed?: Committed
  /** For the log. */
  event: 'item.created' | 'item.replaced' | 'item.unchanged' | 'item.deleted'
  id: string
}

/**
 * POST of an item to a kept feed file (PUPS Feeds "Posting items"), under the server's lock: adds the item, replaces
 * the one it names, or, with `"_pups": { "delete": true }`, deletes it. Answers with the item as stored (or deleted)
 * and its address; a new item gets 201 and its address as Location.
 */
export async function postItem(host: FeedHost, path: string, item: JsonObject, storedText: string | undefined): Promise<PostResult> {
  const stored = parseJsonFeed(storedText)
  if (!stored) throw new FeedError(404, 'not_found', `There is no feed at ${path}`)
  if (!isKept(stored))
    throw new FeedError(409, 'not_pups_controlled', `${path} has no "_pups": { "pupsControlled": true }, so this server doesn't keep it (PUPS Feeds)`)
  const feed = await KeptFeed.open(host, path, stored)
  if (isObject(item._pups) && item._pups.delete === true) {
    const id = itemId(item)
    if (id == undefined) throw new FeedError(400, 'invalid_request', 'A delete names the item by its id')
    const deleted = await feed.delete(id, itemIndex(item))
    if (!deleted) throw new FeedError(404, 'not_found', `The feed has no item "${id}"`)
    return { status: 200, body: { ...deleted }, headers: {}, committed: await feed.commit(), event: 'item.deleted', id }
  }
  const r = await feed.put(item)
  return {
    status: r.created ? 201 : 200, body: { item: r.item, address: r.address }, headers: r.created ? { Location: r.address } : {},
    ...r.changed && { committed: await feed.commit() },
    event: r.created ? 'item.created' : r.changed ? 'item.replaced' : 'item.unchanged', id: itemId(r.item)!,
  }
}
