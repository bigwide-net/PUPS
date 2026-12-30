import {
  FEED_TIMEOUT_MS, feedSubmissions, FetchError, handles, handleText, loadFeed, mentionEndpointOf, readLimited, type Receiver, refId, resolveUrl,
  SEND_PREFIX, SOURCE_ABOUT, splitRef, urlHost,
} from 'pups-inbox'
import { isCleanUrlString, sanitizeText } from 'pups-ui'

/**
 * A post of an id: a stand-alone JSON Feed with one item at https://<host>/posts/<id>, online for POST_TTL_HOURS, and
 * its delivery to the target. A target whose feed names a Feed Submissions endpoint in `_submissions` (a feedboard
 * group, a feed that takes comments) gets the post as a submission; that server then tells those the post answers or
 * names (the Mentions RFC "Who sends"). Any other target gets a webmention (Mentions), at the endpoint that its host's
 * host-meta.json names, and every other host the post names with `@host` a mention by name, from the queue.
 */

export interface Profile {
  host: string
  displayName: string
  description: string
  createdAt: number
  /** The id was renamed: its old host serves only the posts that are still online, and the redirect to `movedTo`. */
  retired?: boolean
  /** On a retired id: the host its id has now. */
  movedTo?: string
}

export interface PostInput {
  markdown: string
  target: string
  title?: string
}

export interface Delivery {
  protocol: 'submission' | 'mention'
  endpoint: string
  /** The endpoint's HTTP status. */
  status: number
  /** Feed Submissions: the status page of the submission. */
  statusUrl?: string
  /** What the endpoint said, if anything. */
  message?: string
}

export type Failure = { ok: false; status: number; error: string; message: string; delivery?: Delivery }
export type Result<T> = { ok: true; value: T } | Failure

export const fail = (status: number, error: string, message: string, delivery?: Delivery): Failure =>
  ({ ok: false, status, error, message, ...delivery && { delivery } })

/** At most this many hosts get a mention by name (Mentions "Both"). */
const MAX_NAMED = 20

export const iso = (ms: number) => new Date(Math.floor(ms / 1000) * 1000).toISOString().replace(/\.\d{3}Z$/, 'Z')

/** A target that is a domain's root names its owner (a mention by name); every other target is answered (a reply). */
export const isRoot = (target: string) => /^https?:\/\/[^/?#]+\/?$/i.test(target)

/** The feed of a post. The item answers the target, unless that is a domain's root. */
export function postFeed(p: Profile, url: string, id: string, post: { html: string; markdown: string; title?: string; target: string }, now: number) {
  const accounts = { socialspec: `@${p.host}` }
  return {
    version: 'https://jsonfeed.org/version/1.1',
    title: p.displayName,
    ...p.description && { description: p.description },
    feed_url: url,
    authors: [{ name: p.displayName }],
    _source: { about: SOURCE_ABOUT, accounts },
    items: [{
      id,
      ...post.title && { title: post.title },
      content_html: post.html,
      date_published: iso(now),
      authors: [{ name: p.displayName }],
      _source: { markdown: post.markdown, ...!isRoot(post.target) && { inReplyTo: post.target }, accounts },
    }],
  }
}

/** A URL from another server that is passed on to the app (endpoint, status page): only clean HTTPS URLs, else undefined. */
const httpsUrl = (u: string) => isCleanUrlString(u, 2048) && /^https:\/\/[^/?#]/i.test(u) ? u : undefined

/** Sends `source` and `target` to an endpoint, form-encoded, and reads what it answers. */
async function send(r: Receiver, protocol: Delivery['protocol'], endpoint: string, source: string, target: string): Promise<Result<Delivery>> {
  let res
  try {
    res = await r.feeds.fetch(endpoint, {
      method: 'POST', body: new URLSearchParams({ source, target }).toString(), redirect: 'manual', signal: AbortSignal.timeout(FEED_TIMEOUT_MS),
      headers: { 'content-type': 'application/x-www-form-urlencoded', accept: 'application/json' },
    })
  } catch (e) {
    return fail(502, 'delivery_failed', `${endpoint} could not be reached: ${(e as Error).message}`, { protocol, endpoint, status: 0 })
  }
  let body: any
  try {
    body = JSON.parse(new TextDecoder().decode(await readLimited(res.body, 16 * 1024) ?? new Uint8Array()))
  } catch {}
  const message = sanitizeText(body?.message, 300)
  const location = res.headers.get('location') ?? (typeof body?.statusUrl == 'string' ? body.statusUrl : undefined)
  const statusUrl = location && httpsUrl(resolveUrl(endpoint, location))
  const d: Delivery = { protocol, endpoint, status: res.status, ...statusUrl && { statusUrl }, ...message && { message } }
  if (res.status >= 200 && res.status < 300) return { ok: true, value: d }
  const later = res.status == 429 || res.status >= 500
  return fail(later ? 502 : 422, later ? 'delivery_failed' : 'rejected', message ?? `${endpoint} answered HTTP ${res.status}`, d)
}

/**
 * Delivers a post: as a submission if the target's feed (or the feed it belongs to, for comment feeds and
 * archives) has `_submissions`, else as a webmention to the endpoint of the target's host.
 */
export async function deliver(r: Receiver, source: string, target: string): Promise<Result<Delivery>> {
  const [url] = splitRef(target)
  if (!isRoot(target)) {
    let submissions
    try {
      submissions = await feedSubmissions(r.feeds, await loadFeed(r.feeds, url))
    } catch (e) {
      if (!(e instanceof FetchError)) throw e
      // Posts here are public, and can't be encrypted (Encrypted Submissions): never an answer in a feed that only some
      // may read (Restricted Feeds).
      if (e.status == 401 || e.status == 403) return fail(422, 'target_restricted', 'Only the members of this feed can read it, but posts of this id are public')
      return fail(e.gone ? 422 : 502, 'target_unreachable', `The target can't be read: ${e.message}`)
    }
    const endpoint = typeof submissions?.url == 'string' ? httpsUrl(resolveUrl(url, submissions.url)) : undefined
    if (endpoint) return send(r, 'submission', endpoint, source, target)
  }
  const host = urlHost(url)!
  const endpoint = await mentionEndpointOf(r, host)
  if (!endpoint) return fail(422, 'no_endpoint', `${host} takes neither submissions (Feed Submissions) for this target nor mentions`)
  return send(r, 'mention', endpoint, source, target)
}

/** Queues mentions by name to the hosts a post names, but not the poster nor the host it was delivered to. */
export async function queueNamed(r: Receiver, source: string, item: { title?: string; content_html: string }, target: string) {
  const skip = new Set([r.ownerHost, urlHost(target)])
  for (const host of handles(handleText({ title: item.title, html: item.content_html })).filter(h => !skip.has(h)).slice(0, MAX_NAMED)) {
    const to = `https://${host}/`
    await r.queue.put(SEND_PREFIX + await refId('send', source, to), { kind: 'send', source, target: to, host, receivedAt: r.now(), attempts: 0 })
  }
}
