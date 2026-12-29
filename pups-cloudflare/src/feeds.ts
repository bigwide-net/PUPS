import {
  type AccessSync, archiveOwner, type CommentFeedOptions, type Committed, FeedError, feedFiles, type FeedHost, isFeedPath, isKeptText, keptFileOwner, postItem, putKeptFeed,
  readItem, syncAccess,
} from 'pups-feeds'
import { commentUrl, feedEncryption, mentionUrl } from 'pups-inbox'
import { POST_URL_TEMPLATE_PROP } from 'pups-ui'
import { announceAccess, restrictedFeed } from './access'
import { authenticate, listFiles, requirePath, requireScope } from './files'
import { fileType, servedType } from 'pups-core'
import { readHostMeta } from './hostmeta'
import { HttpError, json, readLimited } from './http'
import { keyOf, pathFromPublicUrl, publicUrl } from './paths'
import { type Env, type Settings, store } from './settings'
import type { Grant } from './store'
import { feedHostWithHub, websubChanged } from './websub'

/**
 * Kept feeds (PUPS Feeds, pups-feeds): feed files with the `_pups` marker, whose archives (JSON Feed Archives) the
 * server writes. Every write of a feed file or its archives runs under a lock in the Durable Object, so that concurrent
 * posts never lose an item or give out an index twice.
 */

/** How long a lock is held at most, should its holder never return it. */
const LOCK_TTL = 30_000
/** How long a request waits for a lock. */
const LOCK_WAIT = 10_000

export const feedHost = (s: Settings, env: Env): FeedHost => ({
  me: s.me,
  publicUrl: path => publicUrl(path, s)!,
  pathFromPublicUrl: url => pathFromPublicUrl(url, s),
  read: async path => (await env.FILES.get(keyOf(path)))?.text(),
  postUrlTemplate: async () => {
    const hm = await readHostMeta(s, env)
    return hm.stored ? hm.doc.properties?.[POST_URL_TEMPLATE_PROP] : undefined
  },
  now: () => Date.now(),
  ...s.comments && { commentEndpoint: commentUrl({ base: s.ownerOrigin }), encryption: feedEncryption(s.ownerOrigin) },
  ...s.mentions && { mentionEndpoint: mentionUrl({ base: s.ownerOrigin }) },
})

/** Turns the errors of pups-feeds into this server's. */
export async function feedErrors<T>(fn: () => Promise<T>): Promise<T> {
  try {
    return await fn()
  } catch (e) {
    if (e instanceof FeedError) throw new HttpError(e.status, e.code, e.message, e.headers)
    throw e
  }
}

/** The feed file whose lock a write of `path` needs: the feed file itself, or the one of an archive. */
export const feedOf = (path: string, s: Settings) => isFeedPath(path, s.wellKnown) ? path : archiveOwner(path, s.wellKnown)

/** Runs `fn` under the lock of a feed. */
export async function withFeedLock<T>(env: Env, feedPath: string, fn: () => Promise<T>): Promise<T> {
  const db = store(env), name = `feed:${feedPath}`, until = Date.now() + LOCK_WAIT
  let token: string | undefined
  for (let wait = 20; !(token = await db.lock(name, LOCK_TTL)); wait = Math.min(wait * 2, 500)) {
    if (Date.now() > until) throw new HttpError(503, 'busy', `${feedPath} is being written by another request; try again`, { 'Retry-After': '5' })
    await new Promise(r => setTimeout(r, wait))
  }
  try {
    return await fn()
  } finally {
    await db.unlock(name, token)
  }
}

/** Refuses writes of a kept feed's archives and comment feeds (PUPS Feeds "Only the server writes archives", "Publishing comments"). */
export async function refuseKeptFileWrite(path: string, s: Settings, env: Env) {
  const owner = keptFileOwner(path, s.wellKnown)
  const feed = await restrictedFeed(path, s, env)
  if (feed && feed.feedPath != path || owner && isKeptText(await feedHost(s, env).read(owner)))
    throw new HttpError(403, 'forbidden', `This server writes the archives and comment feeds of ${owner ?? feed!.feedPath} (PUPS Feeds). Change its items with PUT or POST of ${owner ?? feed!.feedPath}.`)
}

/**
 * Writes what a kept feed committed, the archives first and the feed file last, under the feed's lock. Throws 507
 * before writing anything if the storage quota would be exceeded. Returns the ETag of the feed file.
 */
export async function writeCommitted(c: Committed, grant: Grant | undefined, s: Settings, env: Env): Promise<string> {
  const db = store(env)
  const encoded = c.files.map(f => ({ ...f, bytes: new TextEncoder().encode(f.text) }))
  const sizes = await Promise.all(encoded.map(async f => (await env.FILES.head(keyOf(f.path)))?.size ?? 0))
  const growth = encoded.reduce((sum, f, i) => sum + f.bytes.byteLength - sizes[i]!, 0)
  if (!await db.reserveStorage(growth, s.maxStorageBytes)) throw new HttpError(507, 'insufficient_storage', 'The storage quota is reached')
  // Stored before the feed file changes, so that an interrupted request is made up for.
  const path = c.files.at(-1)!.path
  const waiting = await db.setting(`access-sync${path}`) as AccessSync | undefined
  // One that goes the same way continues: the newest archive is marked last, so c.sync stays true until then.
  const job = waiting?.restricted == c.restricted ? waiting : c.sync || waiting ? { restricted: c.restricted, after: '' } : undefined
  if (job != waiting) await db.setSetting(`access-sync${path}`, job)
  // The quota doesn't count this version: the last one replaces it at once.
  if (c.guard) await env.FILES.put(keyOf(c.files.at(-1)!.path), c.guard, {
    httpMetadata: { contentType: servedType(fileType(c.files.at(-1)!.path)!) }, customMetadata: { ...grant && { grant: grant.id, client: grant.clientId }, kept: 'true' },
  })
  let etag = ''
  for (const f of encoded) {
    const obj = await env.FILES.put(keyOf(f.path), f.bytes, {
      httpMetadata: { contentType: servedType(fileType(f.path)!) },
      customMetadata: { ...grant && { grant: grant.id, client: grant.clientId }, kept: 'true' },
    })
    etag = obj.httpEtag
  }
  for (const p of c.deletes) {
    const old = await env.FILES.head(keyOf(p))
    if (!old) continue
    await env.FILES.delete(keyOf(p))
    await db.reserveStorage(-old.size, 0)
  }
  if (job) await syncMarks(path, job, s, env)
  return etag
}

/** Archives and comment feeds marked per request after a feed was restricted or opened, within the time that the feed's lock is held. */
const SYNC_BATCH = 200

/**
 * After a write of a kept feed, under its lock: lets the marks of its archives and comment feeds follow, if it was
 * restricted or opened (Restricted Feeds). What is left after SYNC_BATCH files, or after an error, waits for the next
 * writes of the feed: it is stored already, and the marks matter only if the feed file is lost.
 */
async function syncMarks(path: string, job: AccessSync, s: Settings, env: Env) {
  const db = store(env)
  try {
    const left = await syncAccess(job, await feedFiles(path, listFiles(env)), SYNC_BATCH, feedHost(s, env).read, async (p, text, old) => {
      await db.reserveStorage(text.length - old.length, 0)
      await env.FILES.put(keyOf(p), text, { httpMetadata: { contentType: servedType(fileType(p)!) }, customMetadata: { kept: 'true' } })
    })
    await db.setSetting(`access-sync${path}`, left)
  } catch (e) {
    console.error('access.sync_failed', path, e)
  }
}

/** Is `body` a feed file with the marker, written to a feed path? Then the server keeps it instead of storing it. */
export function isKeptPut(path: string, body: Uint8Array, s: Settings): string | undefined {
  if (!isFeedPath(path, s.wellKnown)) return
  const text = new TextDecoder().decode(body)
  let doc: any
  try {
    doc = JSON.parse(text)
  } catch {
    return
  }
  return doc?._pups?.pupsControlled === true ? text : undefined
}

/**
 * PUT of a kept feed file (PUPS Feeds "Writing the feed file"), under the lock and after the preconditions. The
 * response holds the feed file as stored; it has an ETag only if that is the body that was sent.
 */
export async function putKept(path: string, rawPath: string, text: string, exists: boolean, grant: Grant, s: Settings, env: Env): Promise<Response> {
  const host = await feedHostWithHub(s, env)
  const c = await feedErrors(async () => putKeptFeed(host, path, text, exists ? await host.read(path) : undefined))
  const etag = await writeCommitted(c, grant, s, env)
  if (!c.restricted) await websubChanged(path, s, env)
  await announceAccess(path, c.restricted, s, env)
  const url = s.storageBase + rawPath.slice(1)
  return new Response(c.text, {
    status: exists ? 200 : 201,
    headers: {
      'Content-Type': 'application/json; charset=utf-8', 'Content-Location': url,
      ...c.text == text && { ETag: etag }, ...!exists && { Location: url },
    },
  })
}

/**
 * POST of an item to a kept feed file (PUPS Feeds "Posting items"): adds, replaces or deletes an item, and answers with
 * it and its address. `rawPath` is percent-encoded and relative to storage_base.
 */
export async function postItemEndpoint(req: Request, rawPath: string, s: Settings, env: Env): Promise<Response> {
  const grant = await authenticate(req, s, env, true)
  const path = requirePath(rawPath, s)
  requireScope(grant, path)
  if (!isFeedPath(path, s.wellKnown))
    throw new HttpError(405, 'method_not_allowed', 'POST is accepted only on feed files (PUPS Feeds)', { Allow: 'GET, HEAD, PUT, DELETE, OPTIONS' })
  const body = await readLimited(req.body, s.maxUploadBytes)
  if (!body) throw new HttpError(413, 'too_large', `Items may be at most ${s.maxUploadBytes} bytes`)
  const item = await feedErrors(async () => readItem(req.headers.get('content-type'), new TextDecoder().decode(body)))
  const host = await feedHostWithHub(s, env)
  return withFeedLock(env, path, async () => {
    const r = await feedErrors(async () => postItem(host, path, item, await host.read(path)))
    if (r.committed) {
      await writeCommitted(r.committed, grant, s, env)
      if (!r.committed.restricted) await websubChanged(path, s, env)
    }
    console.log(r.event, JSON.stringify({ client: grant.clientId, path, id: r.id }))
    return json(r.body, r.status, r.headers)
  })
}

/**
 * The owner's kept feeds (pups-feeds) for the built-in receiver: approved comments are published in their comment feeds
 * (PUPS Feeds "Publishing comments", commentFeeds()), and shares are counted in their posts' `_shares` (Sharing and
 * Linking, shareCounter()), each under the lock of the post's feed. `ownerPath` maps the URLs of posts to storage
 * paths.
 */
export const serverFeedOptions = async (s: Settings, env: Env, ownerPath: (url: string) => string | undefined): Promise<CommentFeedOptions> => ({
  host: await feedHostWithHub(s, env), wellKnown: s.wellKnown, ownerPath,
  withLock: (feedPath, fn) => withFeedLock(env, feedPath, fn),
  write: async c => void await feedErrors(async () => writeCommitted(c, undefined, s, env)),
})
