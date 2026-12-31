import { isCleanUrlString, sanitizeText } from 'pups-ui'
import { commentContent } from './comment-html'
import { accountHost, handles, handleText, visibleText } from './content'
import { feedEncryption, isSourceKey } from './encrypted'
import { type Feed, FetchError, type FeedSource, fetchDoc, findItem, loadFeed, type Post, readLimited, resolveUrl, sameRef, splitRef, urlHost } from './feeds'
import { COMMENTING_ABOUT, commentItem, type CommentFeeds, isDeletedComment, isSameComment, PUBLISHING, refusal } from './comments'
import { moderateComment, moderationActive, moderationApproves, moderationSettings, type ModerationStore } from './moderation'
import {
  checkRoomForSubmission, excerptHtml, findInboxItem, ForeignInbox, type InboxContext, InboxFull, inboxItem, modifyInbox, publishedItem, putInboxItem,
  removeInboxItem, SOURCE_ABOUT, withModerationNote,
} from './inbox'
import { matchReaction, reactionList, submissionKind } from './reactions'
import { type ShareCounter, type ShareKind, shareKind } from './shares'
import { processSend, queueMentions, RETRY_MS, SEND_PREFIX } from './sender'

/**
 * The built-in receiver: mentions of the owner (Mentions) at /pups/mention, linked from host-meta.json, and comments on
 * the owner's posts (Feed Submissions) at /pups/comments, named in the feeds' `_submissions` by the client. Both go
 * into the inbox (PUPS Inbox). Comments on a feed with `republish: "full"` or `"summary"` wait there for the owner's
 * approval, and are then published in the post's comment feed (Receiver.commentFeeds), in full or as an abstract; with
 * `republish: "no"` (or a value this server doesn't know), the owner only reads them.
 *
 * Feeds that the server keeps may also take reactions, submitted like comments: a submission of one emoji
 * that the feed lists sets its author's reaction, an empty one removes it. Reactions never go into the inbox; the
 * server counts them in the items' `_reactions` (Receiver.commentFeeds).
 *
 * A mention whose source links to one of the owner's posts with `data-feed-href` is a share, quote or link (Sharing and
 * Linking):
 * it goes into the inbox as such, and the server counts it in the post's `_shares` (Receiver.shares), up to the limit,
 * after which the post takes no more.
 *
 * The endpoints do the cheap checks and queue the rest. The queue is worked through after the response has been
 * sent (processQueue(), with the platform's waitUntil), because every check fetches documents from other servers. The
 * same queue holds the mentions that the server sends for the comments it publishes (sender.ts).
 */

export const MENTION_REL = 'https://bigwide.net/ns/mention'
/** At most this many webmentions wait, and at most this many from one source host. */
export const MAX_QUEUE = 100
export const MAX_QUEUE_PER_HOST = 5
/** A job that fails this often (e.g. because it crashed the worker) is dropped. */
const MAX_ATTEMPTS = 3
/** Comment status pages are kept this long (Feed Submissions: at least an hour); those of comments waiting for approval longer. */
export const STATUS_KEEP_MS = 24 * 3600_000
export const PENDING_KEEP_MS = 30 * 24 * 3600_000
/** A comment keeps its own date if it is at most this far from the time of submission (Feed Submissions). */
const DATE_SLACK_MS = 30 * 60_000
/** The policy defaults of Feed Submissions "Policies". */
const POLICY_DEFAULTS = {
  title: 'none', minLength: 2, maxLength: 2000, requireSocialSpec: false, allowEdit: false as TimedRule, allowDelete: false as TimedRule,
  commentLimit: 1000, maxDepth: 5,
  // The features of Comment HTML: a missing one is off.
  allowStyle: false, allowLinks: false, allowCode: false, allowQuote: false, allowImages: false, allowTables: false, allowLists: false,
  allowHeadlines: false, urlAutoLinking: false,
}
/** The deepest nesting of replies that the server publishes. */
const MAX_DEPTH_LIMIT = 10
type Policy = typeof POLICY_DEFAULTS
/** Feed Submissions allowEdit and allowDelete: always, never, or for this many minutes after publication. */
type TimedRule = boolean | number

/** Whether a rule allows a change that was received at `at` (ms) to an item published at `published`, or not yet. */
const allowsChange = (rule: TimedRule, published: string | undefined, at: number) =>
  typeof rule == 'boolean' ? rule : !!rule && (published == undefined || at <= Date.parse(published) + rule * 60_000)
const MAX_TITLE_CHARS = 300
const URL_LIMIT = 2048
const BODY_LIMIT = 16 * 1024

export interface Job {
  kind: 'mention' | 'comment' | 'send'
  source: string
  target: string
  /** Comments: the id of the submission. */
  id?: string
  /** Comments: the key of an encrypted source (Encrypted Submissions). It is never logged, and goes when the job does. */
  sourceKey?: string
  /** Forwarded mentions: the forwarding domain, `https://<host>/` (Mentions "Forwarded mentions"). */
  via?: string
  /** Sending: the host to notify, the deliveries tried so far, and when to try the next one. */
  host?: string
  tries?: number
  due?: number
  receivedAt: number
  attempts: number
}

/** The waiting webmentions. Keys start with a hash of the source host, `<host key>-<job key>`. */
export interface JobQueue {
  get(key: string): Promise<Job | undefined>
  put(key: string, job: Job): Promise<void>
  delete(key: string): Promise<void>
  /** The number of jobs, or of those whose key starts with `prefix`. */
  count(prefix?: string): Promise<number>
  /** The job that was put first. */
  oldest(): Promise<{ key: string; job: Job } | undefined>
}

export type Status = Record<string, unknown> & { status: string }

/** The status pages of comments, each with its expiry. */
export interface StatusStore {
  put(id: string, status: Status, expiresAt: number): Promise<void>
  /** Undefined if there is none, or it has expired. */
  get(id: string): Promise<Status | undefined>
}

/** Everything the receiver needs from the server. */
export interface Receiver extends InboxContext {
  /** The owner's host as handles name it: lowercase, without port. */
  ownerHost: string
  /** The owner's identity, `https://<host>/`. */
  me: string
  feeds: FeedSource
  queue: JobQueue
  statuses: StatusStore
  /** The comment feeds of the owner's kept feeds, if the server keeps feeds: approved comments are published there. */
  commentFeeds?: CommentFeeds
  /** Auto-moderation of comments (moderation.ts): its settings and token counts, if the server offers it. */
  moderation?: ModerationStore
  /** The share counts of the owner's posts (Sharing and Linking), if the server keeps feeds. */
  shares?: ShareCounter
  /** Where verified mentions, replies and shares go. Default: the owner's inbox (inboxDelivery). Comments always go into the inbox. */
  delivery?: MentionDelivery
  /**
   * Whether a feed on another host is the owner's, e.g. because the owner's host-meta.json lists it (Site Profiles
   * "Feeds").
   * Replies to its items then count as replies to the owner (Mentions "Verifying a reply"). Feeds on the owner's host
   * and the feeds this server serves always count.
   */
  ownsFeed?(feed: Feed): Promise<boolean>
  /**
   * The hosts whose forwarded mentions the owner accepts (Mentions "Forwarded mentions"; on PUPS servers
   * /pups/private/mention-senders.json). Without it, the receiver takes no forwarded mentions.
   */
  senders?(): Promise<string[]>
  log(event: string, data?: Record<string, unknown>): void
}

/** A verified mention, reply, share, quote or link (Mentions, Sharing and Linking), as the receiver hands it on. */
export interface Mention {
  /** Stable for the same source and target: `m-…` for mentions by name, `r-…` for the others. */
  id: string
  type: 'mention' | 'reply' | ShareKind
  source: string
  target: string
  post: Post
  /** The author's name and socialspec account, as Mentions "Delivering" says to show them. */
  author?: string
  account?: string
  /** A forwarded mention: the domain that forwarded it, `https://<host>/`, whose mention it is. */
  via?: string
}

/** Where verified mentions go. */
export interface MentionDelivery {
  /** Delivers a mention, or replaces the one with the same id. Throws InboxFull to refuse it. */
  deliver(mention: Mention): Promise<void>
  /** A mention delivered earlier no longer verifies (Mentions "Delivering"). True if there was one to withdraw. */
  withdraw(id: string): Promise<boolean>
}

/** The default delivery: an item in the owner's inbox (PUPS Inbox). A server without an inbox must give its own. */
export const inboxDelivery = (r: Receiver): MentionDelivery => ({
  async deliver(m) {
    await putInboxItem(r, inboxItem(r, m.id, m.type, m.source, m.target, m.post, excerptHtml(m.post), m.author, m.account, undefined, false, false, m.via))
  },
  withdraw: id => removeInboxItem(r, id),
})

/** Whether a URL is the owner's: on the owner's host, or served by this server for the owner. */
const isOwnerUrl = (r: Receiver, url: string) => urlHost(url) == r.ownerHost || r.feeds.ownerPath(url) != undefined

export const mentionUrl = (r: { base: string }) => `${r.base}/pups/mention`
export const commentUrl = (r: { base: string }) => `${r.base}/pups/comments`
export const mentionLink = (r: { base: string }) => ({ rel: MENTION_REL, href: mentionUrl(r) })

/** URLs of this server that it must never fetch: its own receiving endpoints. */
export const isOwnEndpoint = (url: string, base: string) =>
  ['/pups/mention', '/pups/comments', '/pups/inbox'].some(p => url.toLowerCase().startsWith((base + p).toLowerCase()))

/** A short, stable id for inbox items and jobs. */
export async function refId(...parts: string[]): Promise<string> {
  const hash = new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(parts.join('\n'))))
  return btoa(String.fromCharCode(...hash)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '').slice(0, 16)
}

/** Whether a value is an id made with refId(), behind a one-letter kind: `s-` comments, `m-`/`r-` other inbox items, `d-` domains. */
export const isRefId = (id: unknown): id is string => typeof id == 'string' && /^[a-z]-[A-Za-z0-9_-]{16}$/.test(id)

// --- HTTP ----------------------------------------------------------------------------------

/** A request error; becomes `{"error", "message"}`. */
export class ReceiverError extends Error {
  constructor(public status: number, public code: string, message: string, public headers: Record<string, string> = {}) {
    super(message)
  }
}

export const jsonResponse = (body: unknown, status = 200, headers: Record<string, string> = {}) =>
  new Response(JSON.stringify(body, null, 2), { status, headers: { 'content-type': 'application/json; charset=utf-8', ...headers } })

/** Runs an endpoint: ReceiverErrors become JSON error responses. */
export async function answer(fn: () => Promise<Response>): Promise<Response> {
  try {
    return await fn()
  } catch (e) {
    if (e instanceof ReceiverError) return jsonResponse({ error: e.code, message: e.message }, e.status, e.headers)
    throw e
  }
}

const methodNotAllowed = (allow: string) => new ReceiverError(405, 'method_not_allowed', 'Method not allowed', { Allow: allow })

/** A request body as text, at most BODY_LIMIT bytes. Throws 413. */
async function bodyText(req: Request): Promise<string> {
  const bytes = await readLimited(req.body, BODY_LIMIT)
  if (!bytes) throw new ReceiverError(413, 'too_large', 'The request body is too large')
  return new TextDecoder().decode(bytes)
}

/** The fields of a form-encoded body (GET: the query), each at most `max` characters. Throws 400. */
export async function formFields(req: Request, max = URL_LIMIT): Promise<URLSearchParams> {
  const params = req.method == 'GET' || req.method == 'HEAD' ? new URL(req.url).searchParams : new URLSearchParams(await bodyText(req))
  let n = 0
  for (const [name, value] of params)
    if (++n > 100 || name.length > 256 || value.length > max) throw new ReceiverError(400, 'invalid_request', `${name.slice(0, 50)} is too long`)
  return params
}

/**
 * The `source` and `target` of a webmention, form-encoded or JSON, and, unchecked, its `via` (a forwarded mention) and
 * its `source_key` (Encrypted Submissions; an array if it was sent more than once). Throws 400.
 */
export async function webmentionParams(req: Request): Promise<[string, string, unknown, unknown]> {
  if (req.method != 'POST') throw methodNotAllowed('POST, OPTIONS')
  let source: unknown, target: unknown, via: unknown, key: unknown
  if ((req.headers.get('content-type') ?? '').toLowerCase().startsWith('application/json')) {
    let j: any
    try {
      j = JSON.parse(await bodyText(req))
    } catch (e) {
      if (e instanceof ReceiverError) throw e
    }
    source = j?.source
    target = j?.target
    via = j?.via
    key = j?.source_key ?? undefined
  } else {
    const form = await formFields(req)
    source = form.get('source')
    target = form.get('target')
    via = form.get('via') ?? undefined
    const keys = form.getAll('source_key')
    key = keys.length > 1 ? keys : keys[0]
  }
  for (const [name, v] of [['source', source], ['target', target]] as const)
    if (!isCleanUrlString(v, URL_LIMIT) || !/^https?:\/\/[^/?#]+/i.test(v))
      throw new ReceiverError(400, 'invalid_request', `${name} must be an absolute http(s) URL of at most ${URL_LIMIT} characters`)
  if (source == target) throw new ReceiverError(400, 'invalid_request', 'source and target must differ')
  return [source as string, target as string, via, key]
}

// --- Endpoints -----------------------------------------------------------------------------

/** POST /pups/mention (Mentions "Receiving"): checks the request, queues it and answers 202. Undefined if mentions are off. */
export async function mentionEndpoint(req: Request, r: Receiver): Promise<Response | undefined> {
  if (!r.mentions) return
  return answer(async () => {
    const [source, target, via] = await webmentionParams(req)
    if (via != undefined) {
      const host = await allowedSender(r, via)
      if (!target.includes('#') && target != `https://${host}/`)
        throw new ReceiverError(400, 'invalid_request', `target must be https://${host}/ (via) or a feed item (feed URL + #id)`)
      await enqueue(r, { kind: 'mention', source, target, via: `https://${host}/` })
      return jsonResponse({ message: 'Accepted. The mention is checked shortly.' }, 202)
    }
    if (!target.includes('#') && target != `https://${r.ownerHost}/` && target != r.me)
      throw new ReceiverError(400, 'invalid_request', `target must be https://${r.ownerHost}/ or a feed item (feed URL + #id)`)
    await enqueue(r, { kind: 'mention', source, target })
    return jsonResponse({ message: 'Accepted. The mention is checked shortly.' }, 202)
  })
}

/** A hostname as PUPS normalizes it: lowercase ASCII, no port. */
const HOST_NAME = /^(?=.{1,253}$)([a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9-]{2,63}$/

/** Whether a string is a host name that a list of senders may hold: lowercase ASCII, no port, at least one dot. */
export const isSenderHost = (s: unknown): s is string => typeof s == 'string' && HOST_NAME.test(s)

/**
 * The host of a forwarded mention's `via`, if it is `https://<host>/` and the owner accepts forwarded mentions from it.
 * Throws 400 for a malformed `via` or a receiver that takes no forwarded mentions, and 403 `sender_not_allowed`.
 */
async function allowedSender(r: Receiver, via: unknown): Promise<string> {
  if (!r.senders) throw new ReceiverError(400, 'invalid_request', "This receiver doesn't accept forwarded mentions (via)")
  const host = typeof via == 'string' ? /^https:\/\/([^/?#:@]+)\/$/.exec(via)?.[1] : undefined
  if (!isSenderHost(host)) throw new ReceiverError(400, 'invalid_request', 'via must be the root URL of a domain, https://<host>/')
  if (host == r.ownerHost) throw new ReceiverError(400, 'invalid_request', "via can't be the owner's own domain")
  if (!(await r.senders()).includes(host)) throw new ReceiverError(403, 'sender_not_allowed', `The owner doesn't accept mentions forwarded by ${host}`)
  return host
}

/**
 * POST /pups/comments (Feed Submissions "Submitting"): only comments on posts of the owner's feeds whose
 * `_submissions.url` is this endpoint. Answers 201 with a status page. Undefined if comments are off.
 */
export async function commentEndpoint(req: Request, r: Receiver): Promise<Response | undefined> {
  if (!r.comments || !r.inbox) return
  return answer(async () => {
    const [source, target, , sourceKey] = await webmentionParams(req)
    if (sourceKey != undefined && !isSourceKey(sourceKey))
      throw new ReceiverError(400, 'invalid_request', 'source_key must be 32 bytes in base64url without padding, 43 characters (Encrypted Submissions)')
    if (sourceKey && !feedEncryption(r.base).length) throw new ReceiverError(400, 'encryption-unsupported', "This server can't decrypt comments")
    const post = await commentTarget(r, target)
    const id = `s-${await refId(source)}`
    const existing = await findInboxItem(r, id).catch(e => {
      // Reactions don't need the inbox.
      if (e instanceof ForeignInbox && post.reactions) return undefined
      if (e instanceof ForeignInbox) throw new ReceiverError(400, 'moderation-unavailable', "The owner's inbox is not available.")
      throw e
    })
    if (existing && !sameRef(existing._inbox?.target, target))
      throw new ReceiverError(400, 'in-reply-to-mismatch', 'This source was submitted to another post')
    // A published comment may always be sent again, to change notifyReplies (Feed Submissions "Edits and deletes");
    // processComment() decides.
    // So may a reaction, which can always be changed (Reactions): in a feed with reactions, only processComment() can
    // tell.
    if (existing && !post.reactions && !post.policy!.allowEdit && !post.policy!.allowDelete && !await r.commentFeeds?.published(target, id))
      throw new ReceiverError(400, 'edit-not-allowed', 'This comment was submitted already, and the feed allows neither edits nor deletes')
    if (post.deleted && !existing && !await r.commentFeeds?.published(target, id)) throw new ReceiverError(400, 'target-gone', 'The comment was deleted')
    try {
      // The owner's own comments don't go into the inbox, nor do reactions; whether it is one is known only later.
      if (!isOwnerUrl(r, source) && !post.reactions) await checkRoomForSubmission(r, id, urlHost(source))
    } catch (e) {
      if (e instanceof InboxFull) throw new ReceiverError(400, 'moderation-unavailable', `${e.message} Try again later.`)
      throw e
    }
    await writeStatus(r, id, { status: 'waiting' })
    await enqueue(r, { kind: 'comment', source, target, id, ...sourceKey && { sourceKey } })
    const statusUrl = `${commentUrl(r)}/status/${id}`
    return jsonResponse({ status: 'waiting', guid: id, statusUrl }, 201, { Location: statusUrl })
  })
}

/** GET /pups/comments/status/<id> (Feed Submissions "Response and status"). Undefined for ids that can't exist. */
export async function commentStatusEndpoint(req: Request, id: string, r: Receiver): Promise<Response | undefined> {
  if (!r.comments || !r.inbox || !/^s-[A-Za-z0-9_-]{16}$/.test(id)) return
  return answer(async () => {
    if (req.method != 'GET' && req.method != 'HEAD') throw methodNotAllowed('GET, HEAD')
    const s = await r.statuses.get(id)
    if (!s) throw new ReceiverError(404, 'not_found', 'No such submission, or its status has expired')
    return jsonResponse(s, 200, { 'Cache-Control': 'no-store' })
  })
}

/** What a submission answers, and the rules that apply to it: see commentTarget(). */
interface Target {
  /** The comments policy, if the feed takes comments; with reactions, with a `minLength` of at least 2 (Reactions). */
  policy?: Policy
  republish: string
  /** The reactions the feed takes, in its order, if it takes any, and this server counts them: in a kept feed. */
  reactions?: string[]
  /** The depth a comment would have: 1 on a post, 2 on a comment on a post. */
  depth: number
  /** Whether it is the stub of a deleted comment: only the replies it has can still be changed and deleted. */
  deleted: boolean
}

/**
 * What a comment answers, if it may be commented on or reacted to here: a post, or a comment published in a comment
 * feed of a kept feed (a reply). Returns the policies and `republish` of the post's feed. Throws 400 otherwise (Feed
 * Submissions:
 * the cheap checks are synchronous).
 */
async function commentTarget(r: Receiver, target: string): Promise<Target> {
  const [url, id] = splitRef(target)
  if (id == undefined) throw new ReceiverError(400, 'invalid_request', 'Only comments on posts and comments are accepted: target must be a feed URL + #id')
  if (r.feeds.ownerPath(url) == undefined) throw new ReceiverError(400, 'invalid_request', 'target is not a feed on this server')
  let s, exists, open, depth, deleted = false
  if (r.commentFeeds?.isCommentFeed(url)) {
    // A reply: the feed's rules apply, also to the post that the thread belongs to.
    const reply = await r.commentFeeds.reply(target)
    if (!reply) throw new ReceiverError(400, 'target-gone', "The comment isn't published (anymore)")
    ;[s, exists, open, depth, deleted] = [reply.submissions, true, reply.open, reply.depth, reply.deleted]
  } else {
    let found
    try {
      found = await findItem(r.feeds, target)
    } catch (e) {
      if (e instanceof FetchError) throw new ReceiverError(400, 'target-gone', `The target feed can't be read: ${e.message}`)
      throw e
    }
    ;[s, exists, open, depth] = [await submissionsOf(r, found.feed), !!found.item, !!found.item?.allowComments, 1]
  }
  if (s?.url !== commentUrl(r)) throw new ReceiverError(400, 'invalid_request', "This feed doesn't accept comments at this endpoint")
  const policies = s.policies && typeof s.policies == 'object' && !Array.isArray(s.policies) ? s.policies : {}
  const policy = policies.comments && typeof policies.comments == 'object' && !Array.isArray(policies.comments) ? toPolicy(policies.comments) : undefined
  // Reactions are counted only where the server writes the items: in a kept feed (Reactions "Reactions on the server").
  const list = exists ? reactionList(policies.reactions) : []
  const reactions = list.length && await r.commentFeeds?.isPublishable(target) ? list : undefined
  if (!policy && !reactions) throw new ReceiverError(400, 'comments-disabled', 'This feed accepts no comments')
  if (!exists) throw new ReceiverError(400, 'target-gone', "The post doesn't exist")
  if (!open) throw new ReceiverError(400, 'comments-disabled', 'The post is closed for comments')
  // With reactions, which have no depth, processComment() checks it once it knows that the submission is a comment
  // (Reactions "Synchronous checks").
  if (policy && !reactions && depth > policy.maxDepth) throw new ReceiverError(400, 'max-depth', `Replies are nested at most ${policy.maxDepth} levels deep here`)
  if (policy && reactions) policy.minLength = Math.max(2, policy.minLength)
  return { ...policy && { policy }, ...reactions && { reactions }, depth, deleted, republish: typeof s.republish == 'string' ? s.republish : 'no' }
}

/**
 * The `_submissions` that apply to a feed of the owner. For a JSON Feed archive, those of its feed file at
 * `_archive.updates_url`: archives don't carry their own (PUPS Feeds "Receiving comments", JSON Feed Archives).
 */
async function submissionsOf(r: Receiver, feed: Feed): Promise<Record<string, any> | undefined> {
  if (feed.updates == undefined) return feed.submissions
  const main = resolveUrl(feed.url, feed.updates)
  if (r.feeds.ownerPath(main) == undefined) return
  try {
    return (await loadFeed(r.feeds, main)).submissions
  } catch (e) {
    if (e instanceof FetchError) throw new ReceiverError(400, 'target-gone', `The feed of the archive can't be read: ${e.message}`)
    throw e
  }
}

/** A comments policy with the defaults of Feed Submissions, and values of the wrong type ignored. */
/** The longest comment a feed's policy can allow. */
const MAX_COMMENT_CHARS = 20000

function toPolicy(p: Record<string, unknown>): Policy {
  const out = { ...POLICY_DEFAULTS }
  for (const [k, dflt] of Object.entries(POLICY_DEFAULTS) as [keyof Policy, unknown][])
    if (typeof p[k] == typeof dflt && (k != 'title' || ['required', 'allowed', 'none'].includes(p[k] as string)))
      (out as Record<string, unknown>)[k] = p[k]
  for (const k of ['allowEdit', 'allowDelete'] as const)
    if (Number.isSafeInteger(p[k]) && (p[k] as number) >= 0) out[k] = p[k] as number
  out.maxDepth = Number.isInteger(out.maxDepth) ? Math.max(1, Math.min(MAX_DEPTH_LIMIT, out.maxDepth)) : POLICY_DEFAULTS.maxDepth
  // Lengths are whole numbers, and a comment has at most MAX_COMMENT_CHARS characters, whatever the feed says.
  out.maxLength = Number.isInteger(out.maxLength) ? Math.max(1, Math.min(MAX_COMMENT_CHARS, out.maxLength)) : POLICY_DEFAULTS.maxLength
  out.minLength = Number.isInteger(out.minLength) ? Math.max(0, Math.min(out.maxLength, out.minLength)) : POLICY_DEFAULTS.minLength
  return out
}

export const writeStatus = (r: Receiver, id: string, status: Status) =>
  r.statuses.put(id, { ...status, guid: id }, r.now() + (status.status == 'pending' ? PENDING_KEEP_MS : STATUS_KEEP_MS))

// --- Queue ---------------------------------------------------------------------------------

/**
 * Queues a job. The key starts with a hash of the source host, so that the limit per host is a prefix count; the
 * same source and target replace a waiting job instead of adding one, unless their key differs: anybody can send a
 * webmention with a wrong one (Encrypted Submissions). Throws 429 if the queue is full.
 */
export async function enqueue(r: Receiver, job: Omit<Job, 'receivedAt' | 'attempts'>) {
  const hostKey = await refId(urlHost(job.source) ?? '')
  const key = `${hostKey}-${await refId(job.kind, job.source, job.target, ...job.via ? [job.via] : [], ...job.sourceKey ? [job.sourceKey] : [])}`
  if (!await r.queue.get(key)) {
    const retry = { 'Retry-After': '60' }
    if (await r.queue.count() - await r.queue.count(SEND_PREFIX) >= MAX_QUEUE)
      throw new ReceiverError(429, 'too_many_requests', 'Too many webmentions are waiting. Try again later.', retry)
    if (await r.queue.count(`${hostKey}-`) >= MAX_QUEUE_PER_HOST)
      throw new ReceiverError(429, 'too_many_requests', 'Too many webmentions from this host are waiting. Try again later.', retry)
  }
  await r.queue.put(key, { ...job, receivedAt: r.now(), attempts: 0 })
  r.log('mention.queued', { kind: job.kind, source: job.source, target: job.target, ...job.via && { via: job.via } })
}

/**
 * Works through the queue, oldest first, within a time budget and a number of jobs (every job fetches documents,
 * and platforms limit the subrequests of a request). A mention to send again later is queued as received when it is
 * due, which puts it behind the jobs that are; where the order is that of writing, a job that isn't due yet is written
 * again, and the round ends when it comes up a second time. Returns the number of jobs done.
 */
export async function processQueue(r: Receiver, { maxJobs = 20, budgetMs = 20_000 } = {}): Promise<number> {
  const start = Date.now()
  const later = new Set<string>()
  let done = 0
  while (done < maxJobs && Date.now() - start < budgetMs) {
    const next = await r.queue.oldest()
    if (!next || later.has(next.key)) break
    const { key } = next
    if (next.job.due != undefined && next.job.due > r.now()) {
      later.add(key)
      await r.queue.put(key, next.job)
      continue
    }
    const job = { ...next.job, attempts: next.job.attempts + 1 }
    if (job.attempts > MAX_ATTEMPTS) {
      const { sourceKey: _, ...logged } = job
      r.log(job.kind == 'send' ? 'send.dropped' : 'mention.dropped', { job: logged })
      if (job.kind == 'comment' && job.id)
        await writeStatus(r, job.id, { status: 'failure', code: 'moderation-unavailable', text: 'The comment could not be processed.' })
      await r.queue.delete(key)
      continue
    }
    // Counted before the work, so that a job that crashes the worker is dropped eventually.
    await r.queue.put(key, job)
    if (job.kind == 'send') {
      const tries = (job.tries ?? 0) + 1
      if (await processSend(r, job) && tries <= RETRY_MS.length) {
        const due = r.now() + RETRY_MS[tries - 1]!
        later.add(key)
        await r.queue.put(key, { ...job, attempts: 0, tries, due, receivedAt: due })
      } else if ((await r.queue.get(key))?.receivedAt == job.receivedAt) await r.queue.delete(key)
      done++
      continue
    }
    try {
      await (job.kind == 'comment' ? processComment(r, job) : processMention(r, job))
    } catch (e) {
      if (!(e instanceof ForeignInbox)) throw e
      r.log('inbox.foreign', { error: e.message })
      if (job.kind == 'comment' && job.id)
        await writeStatus(r, job.id, { status: 'failure', code: 'moderation-unavailable', text: "The owner's inbox is not available." })
    }
    // A job that was queued again while it ran (an edit) stays for the next round.
    const again = await r.queue.get(key)
    if (!again || again.receivedAt == job.receivedAt) await r.queue.delete(key)
    done++
  }
  return done
}

// --- Mentions (Mentions "Verifying") ---------------------------------------------------------

/** Whose mention a job is: the owner's, or for a forwarded mention, the forwarding domain's (Mentions "Forwarded mentions"). */
interface Owner {
  host: string
  via?: string
  /** Whether a feed that isn't on the owner's host is the owner's anyway. */
  owns(url: string, feed: Feed): Promise<boolean>
}

const FEED_REL = 'https://bigwide.net/ns/feed'

function ownerOf(r: Receiver, via: string | undefined): Owner {
  if (via == undefined) return { host: r.ownerHost, owns: async (url, feed) => r.feeds.ownerPath(url) != undefined || !!await r.ownsFeed?.(feed) }
  const host = urlHost(via)!
  let listed: Promise<string[]> | undefined
  return { host, via, owns: async (_, feed) => {
    const feeds = await (listed ??= listedFeeds(r, host))
    return feeds.includes(feed.url) || (feed.updates != undefined && feeds.includes(resolveUrl(feed.url, feed.updates)))
  } }
}

/** The feeds a domain's host-meta.json lists (Site Profiles "Feeds"), fetched over HTTPS from the domain itself; [] if it can't be read. */
async function listedFeeds(r: Receiver, host: string): Promise<string[]> {
  try {
    const doc = await fetchDoc(r.feeds, `https://${host}/.well-known/host-meta.json`)
    if (!doc.url.startsWith('https://') || urlHost(doc.url) != host) return []
    const links = JSON.parse(doc.body)?.links
    return Array.isArray(links) ? links.filter(l => l?.rel == FEED_REL && typeof l.href == 'string').map(l => l.href as string) : []
  } catch (e) {
    if (e instanceof FetchError || e instanceof SyntaxError) return []
    throw e
  }
}

async function processMention(r: Receiver, { source, target, via }: Job) {
  const delivery = r.delivery ?? (r.inbox ? inboxDelivery(r) : undefined)
  if (!delivery) throw new Error('A receiver without an inbox needs a delivery')
  const owner = ownerOf(r, via)
  const reply = target.includes('#')
  const id = (reply ? 'r-' : 'm-') + await (via ? refId(source, target, via) : refId(source, target))
  const log = (result: string, extra: Record<string, unknown> = {}) => r.log(`mention.${result}`, { source, target, ...via && { via }, ...extra })
  // A share that no longer verifies is no longer counted (Sharing and Linking "Share counts"). Only the owner's own
  // posts count shares.
  const uncount = async () => {
    if (reply && !via && await r.shares?.count(target, source, false) == 'removed') r.log('share.removed', { source, target })
  }
  let found
  try {
    found = await findItem(r.feeds, source)
  } catch (e) {
    if (!(e instanceof FetchError)) throw e
    // A deleted post withdraws its mention; any other error changes nothing (Mentions "Delivering").
    if (e.gone) await uncount()
    if (e.gone && await delivery.withdraw(id)) log('removed', { reason: e.message })
    else log('invalid', { reason: e.message })
    return
  }
  const post = found.item
  if (!post) {
    if (found.complete) await uncount()
    if (found.complete && await delivery.withdraw(id)) log('removed', { reason: 'item not found' })
    else log('invalid', { reason: 'item not found' })
    return
  }
  if (urlHost(source) == owner.host) return log('ignored', { reason: "the owner's own post" })
  // A link to the target with data-feed-href makes a share, quote or link (Sharing and Linking "Receiving"); only
  // without one is it a reply.
  const kind = reply ? shareKind(post.feedLinks, href => sameRef(href, target)) : undefined
  if (kind) return processShare(r, owner, delivery, id, kind, source, target, post, found.feed)
  await uncount()
  const valid = reply ? await replyTargetsOwner(r, owner, post, found.feed, target) : handles(handleText(post)).includes(owner.host)
  if (valid == undefined) return log('invalid', { reason: 'the target could not be checked' })
  if (!valid) {
    if (await delivery.withdraw(id)) log('removed', { reason: 'no longer mentions the owner' })
    else log('invalid', { reason: "doesn't mention the owner" })
    return
  }
  const [author, account] = attribution(post, found.feed, found.feed.url)
  try {
    await delivery.deliver({ id, type: reply ? 'reply' : 'mention', source, target, post, author, account, ...via && { via } })
  } catch (e) {
    if (!(e instanceof InboxFull)) throw e
    return log('refused', { reason: e.message })
  }
  log('delivered', { type: reply ? 'reply' : 'mention' })
}

/**
 * A share, quote or link of the owner's post `target` (Sharing and Linking "Receiving"): counted in the post's
 * `_shares`, and delivered to the inbox with its kind as type, unless the post takes no more shares.
 */
async function processShare(r: Receiver, owner: Owner, delivery: MentionDelivery, id: string, kind: ShareKind, source: string, target: string,
  post: Post, feed: Feed) {
  const log = (result: string, extra: Record<string, unknown> = {}) => r.log(`mention.${result}`, { source, target, ...owner.via && { via: owner.via }, ...extra })
  const valid = await targetsOwner(r, owner, target)
  if (valid == undefined) return log('invalid', { reason: 'the target could not be checked' })
  if (!valid) {
    if (await delivery.withdraw(id)) log('removed', { reason: "the target isn't the owner's" })
    else log('invalid', { reason: "the target isn't the owner's" })
    return
  }
  if (!owner.via && await r.shares?.count(target, source, true) == 'capped') return r.log('share.capped', { source, target })
  const [author, account] = attribution(post, feed, feed.url)
  try {
    await delivery.deliver({ id, type: kind, source, target, post, author, account, ...owner.via && { via: owner.via } })
  } catch (e) {
    if (!(e instanceof InboxFull)) throw e
    return log('refused', { reason: e.message })
  }
  log('delivered', { type: kind })
}

/**
 * Does a post answer the target, and is the target the owner's item (Mentions "Verifying a reply")? Undefined if that
 * can't be decided now.
 */
const replyTargetsOwner = (r: Receiver, owner: Owner, post: Post, feed: Feed, target: string) => targetsOwner(r, owner, target, item => feed.page
  // An HTML page links to the target, or to the target item's permalink.
  ? post.links.some(l => sameRef(l, target) || (item.url != undefined && l == item.url))
  : sameRef(post.inReplyTo, target))

/**
 * Is the target the owner's item (Mentions "Verifying a reply"), and does `answers` accept it? Undefined if that can't
 * be decided now.
 */
async function targetsOwner(r: Receiver, owner: Owner, target: string, answers = (_: Post) => true): Promise<boolean | undefined> {
  let t
  try {
    t = await findItem(r.feeds, target)
  } catch (e) {
    if (!(e instanceof FetchError)) throw e
    return e.gone ? false : undefined
  }
  if (!t.item) return t.complete ? false : undefined
  if (!answers(t.item)) return false
  const [url] = splitRef(target)
  if (urlHost(url) == owner.host || await owner.owns(url, t.feed)) return true
  // Republished for the owner: the item carries the owner's account, in a feed with submissions.
  if (accountHost(t.item.account) != owner.host) return false
  try {
    return await feedSubmissions(r.feeds, t.feed) != undefined
  } catch (e) {
    if (!(e instanceof FetchError)) throw e
    return e.gone ? false : undefined
  }
}

/** How many feeds feedSubmissions follows: comment feeds up to the deepest reply, an archive, the feed file. */
const MAX_FEED_HOPS = 13

/**
 * The Feed Submissions `_submissions` that apply to a feed on another host (PUPS Feeds "Receiving comments"): its own;
 * for a JSON Feed archive, those of its feed file (`_archive.updates_url`); for a PUPS Feeds comment feed, which
 * carries none, those of the feed it belongs to, found by following `_pups.inReplyTo` (a post in the feed file or an
 * archive, or a comment in the comment feed one level up). Only on the same host. Undefined if there are none.
 */
export async function feedSubmissions(src: FeedSource, feed: Feed): Promise<Record<string, any> | undefined> {
  const host = urlHost(feed.url)
  const seen = new Set<string>()
  for (let hop = 0; hop < MAX_FEED_HOPS; hop++) {
    seen.add(feed.url)
    const ref = feed.updates ?? (feed.submissions == undefined ? feed.parent : undefined)
    if (ref == undefined) return feed.submissions
    const [next] = splitRef(resolveUrl(feed.url, ref))
    if (urlHost(next) != host || seen.has(next)) return
    feed = await loadFeed(src, next)
  }
}

/**
 * The author's name and account for the inbox (Mentions "Delivering", Feed Submissions "Authorship"). An account on the
 * source's own host is the author's; one on another host only if the source is a feed that republishes submissions,
 * which checked it. The feed's account is the author's only in a feed without submissions.
 */
function attribution(post: Post, feed: Feed, sourceUrl: string): [string | undefined, string | undefined] {
  const account = post.account ?? (feed.submissions == undefined ? feed.account : undefined)
  const host = accountHost(account)
  const trusted = host != undefined && (host == urlHost(sourceUrl) || feed.submissions != undefined)
  return [post.author ?? urlHost(sourceUrl), trusted ? `@${host}` : undefined]
}

// --- Comments (Feed Submissions) ----------------------------------------------------------------------

/**
 * Deletes a published comment from its comment feed, where a stub stays if it has replies, and from the inbox if it was
 * published without review, and queues its mentions again, so that receivers drop them. Returns the comment as it was.
 */
export async function withdrawComment(r: Receiver, target: string, id: string) {
  if (!r.commentFeeds) return
  const answered = await r.commentFeeds.item(target)
  const removed = await r.commentFeeds.unpublish(target, id)
  if (!removed) return
  try {
    await modifyInbox(r, items => {
      const before = items.length
      items.splice(0, before, ...items.filter(i => i.id != id || i._inbox?.type == 'submission'))
      return items.length < before
    })
  } catch (e) {
    if (!(e instanceof ForeignInbox)) throw e
  }
  await queueMentions(r, [{ address: removed.address, before: removed.item, answered }])
  return removed
}

/** Puts a comment that was published without review into the inbox. It is published already, so a full inbox only skips it. */
async function notifyPublished(r: Receiver, item: Record<string, any>) {
  try {
    await putInboxItem(r, item)
  } catch (e) {
    if (!(e instanceof InboxFull || e instanceof ForeignInbox)) throw e
    r.log('comment.not-notified', { id: item.id, reason: e.message })
  }
}

async function processComment(r: Receiver, job: Job) {
  const { source, sourceKey } = job
  const id = job.id!
  const fail = async (code: string, text: string) => {
    await writeStatus(r, id, { status: 'failure', code, text })
    r.log('comment.rejected', { source, code, text })
  }
  let target
  try {
    target = await commentTarget(r, job.target)
  } catch (e) {
    if (!(e instanceof ReceiverError)) throw e
    return fail(e.code == 'invalid_request' ? 'target-gone' : e.code, e.message)
  }
  const { policy, reactions } = target
  const existing = await findInboxItem(r, id).catch(e => {
    if (e instanceof ForeignInbox && reactions) return undefined
    throw e
  })
  const published = await r.commentFeeds?.published(job.target, id)
  const deleted = isDeletedComment(published?.item)
  // While it waits for approval, an item isn't published yet.
  const allows = (rule?: TimedRule) => rule != undefined && allowsChange(rule, published && String(published.item.date_published), job.receivedAt)
  let found, gone = false
  try {
    found = await findItem(r.feeds, source, { key: sourceKey })
    gone = !found.item && found.complete
  } catch (e) {
    if (!(e instanceof FetchError)) throw e
    // Only a 410 deletes; a 404 or any other error changes nothing (Feed Submissions "Edits and deletes").
    if (e.status != 410) return fail(e.failure ?? 'fetch-failed', e.message)
    gone = true
  }
  if (gone) {
    // A deleted reaction is removed, if it is still its account's current one (Reactions "One reaction per account").
    if (reactions && await r.commentFeeds!.unreact(job.target, source, reactions)) {
      await writeStatus(r, id, { status: 'deleted' })
      r.log('reaction.deleted', { source, target: job.target })
      return
    }
    if (deleted) return void await writeStatus(r, id, { status: 'deleted' })
    if ((existing || published) && allows(policy?.allowDelete)) {
      await removeInboxItem(r, id)
      if (published) await withdrawComment(r, job.target, id)
      await writeStatus(r, id, { status: 'deleted' })
      r.log('comment.deleted', { source })
      return
    }
    return fail('item-not-found', published && policy?.allowDelete ? 'It is too late to delete this comment; it stays published.' : 'The comment is not in the author feed.')
  }
  const post = found!.item
  if (!post) return fail(found!.feed.page ? 'invalid-feed' : 'ambiguous-source', 'The comment could not be found in the author feed.')
  if (found!.feed.page) return fail('invalid-feed', 'The author feed must be an RSS 2.0 or JSON Feed.')
  if (post.inReplyTo == undefined) return fail('in-reply-to-missing', 'The comment has no inReplyTo.')
  if (!sameRef(post.inReplyTo, job.target)) return fail('in-reply-to-mismatch', "The comment's inReplyTo is not the post it was submitted to.")
  // Only those who may read a restricted feed may answer in it (Restricted Feeds); checked after the source, so that an
  // answer never tells who is a member.
  const own = isOwnerUrl(r, source) && isOwnerUrl(r, found!.feed.url)
  if (!own && await r.commentFeeds?.refuses(job.target, urlHost(found!.feed.url)!))
    return fail('restricted', 'Only the members of this feed can comment here.')
  // What the owner writes in a restricted feed never gets into another one.
  const secret = own ? await r.commentFeeds?.restricted(source) : undefined
  if (secret && secret != await r.commentFeeds!.restricted(job.target)) return fail('fetch-failed', 'The author feed is restricted.')
  // Its replies answered what it said: a stub never gets a new text, and takes no new replies or reactions.
  if (deleted) return fail('edit-not-allowed', "The comment was deleted, and can't be published again.")
  if (target.deleted && !published) return fail('target-gone', 'The comment was deleted.')
  if (reactions) {
    const kind = submissionKind(post)
    if (kind.kind != 'comment') return processReaction(r, job, reactions, post, found!.feed, kind.kind == 'reaction' ? kind.text : undefined, !!existing, fail)
  }
  if (!policy) return fail('comments-disabled', 'This feed accepts reactions, but no comments.')
  if (target.depth > policy.maxDepth) return fail('max-depth', `Replies are nested at most ${policy.maxDepth} levels deep here.`)
  const editNotAllowed = () => fail('edit-not-allowed', policy.allowEdit ? 'It is too late to edit this comment.' : "This comment was submitted already, and the feed doesn't allow edits.")
  // An edit of a published comment that changes only notifyReplies is allowed anyway, so that is decided below.
  if (existing && !published && !policy.allowEdit) return editNotAllowed()
  if (target.republish == 'summary' && !(typeof post.url == 'string' && /^https?:\/\//i.test(post.url) && isCleanUrlString(post.url)))
    return fail('link-missing', 'Only an abstract of the comment is published here, so it needs a link to its full text.')
  let account = post.account ?? found!.feed.account
  const sourceHost = urlHost(found!.feed.url)
  if (policy.requireSocialSpec && account == undefined) return fail('socialspec-missing', 'The comment needs a socialspec account.')
  if (account != undefined && accountHost(account) != sourceHost) {
    if (policy.requireSocialSpec) return fail('socialspec-mismatch', 'The socialspec account must be on the host of the author feed.')
    account = undefined
  }
  const title = sanitizeText(post.title, 1000)
  if (policy.title == 'required' && title == undefined) return fail('title-required', 'The comment needs a title.')
  if (policy.title == 'none' && title != undefined) return fail('title-not-allowed', 'Comments here have no title.')
  if (title != undefined && [...title].length > MAX_TITLE_CHARS) return fail('title-too-long', `The title is longer than ${MAX_TITLE_CHARS} characters.`)
  // The content as Comment HTML allows it with the policy's features, normalized; it is what the inbox shows and what
  // is published.
  const content = commentContent(post, policy)
  // The status page is public: it says nothing about what is in an encrypted comment (Encrypted Submissions).
  if (!content.ok) return fail(content.code, !sourceKey || ['empty-content', 'too-short', 'too-long'].includes(content.code) ? content.text
    : "The formatting of the comment isn't allowed here.")

  const now = r.now()
  const date = post.date != undefined && Math.abs(Date.parse(post.date) - now) <= DATE_SLACK_MS ? post.date
    : new Date(Math.floor(now / 1000) * 1000).toISOString().replace(/\.\d{3}Z$/, 'Z')
  // Published after the owner approves it, in full or as an abstract, and only in a kept feed, which has comment feeds.
  const approve = PUBLISHING.includes(target.republish) && !!await r.commentFeeds?.isPublishable(job.target)
  const item = inboxItem(r, id, 'submission', source, job.target, { ...post, date, encrypted: !!sourceKey }, content.html, post.author ?? sourceHost,
    account == undefined ? undefined : `@${accountHost(account)}`, approve ? target.republish : undefined, !!published, !!r.commentFeeds?.isCommentFeed(job.target))
  if (content.markdown != undefined) item._source = { about: SOURCE_ABOUT, ...item._source, markdown: content.markdown }
  if (post.notifyReplies === false) item._commenting = { about: COMMENTING_ABOUT, notifyReplies: false }
  if (published && isSameComment(item, published.item)) {
    // Sent again without a change: nothing to approve.
    await removeInboxItem(r, id)
    await writeStatus(r, id, { status: 'success', pubDate: published.item.date_published ?? date, pubUrl: published.address })
    r.log('comment.unchanged', { source, target: job.target })
    return
  }
  // Published without review: the owner's own comment, that of a member of a restricted feed, one that auto-moderation finds
  // acceptable, or a change of notifyReplies.
  // Returns the comment's address once it is published.
  const publishNow = async (why: string, extra: Record<string, unknown> = {}): Promise<string | undefined> => {
    await removeInboxItem(r, id)
    const pubDate = published?.item.date_published ?? date
    if (!approve) {
      await writeStatus(r, id, { status: 'success', pubDate })
      r.log(`comment.${why}`, { source, target: job.target, published: false, ...extra })
      return
    }
    let pubUrl, after
    try {
      pubUrl = await r.commentFeeds!.publish(job.target, now => after = commentItem(item, now == 'summary' ? 'summary' : undefined))
    } catch (e) {
      const x = refusal(e)
      if (!x) throw e
      await fail(x.code == 'conflict' ? 'target-gone' : x.code, x.message)
      return
    }
    if (why != 'notify-replies') await queueMentions(r, [{ address: pubUrl, before: published?.item, after, answered: await r.commentFeeds!.item(job.target) }])
    await writeStatus(r, id, { status: 'success', pubDate, pubUrl })
    r.log(`comment.${why}`, { source, target: job.target, published: true, url: pubUrl, ...extra })
    return pubUrl
  }
  // A change of notifyReplies alone needs neither approval nor allowEdit (Feed Submissions "Edits and deletes"), and
  // changes no mentions.
  if (published && isSameComment(item, published.item, true)) return void await publishNow('notify-replies')
  if (published && !allows(policy.allowEdit)) return editNotAllowed()
  // The owner's own comment needs no approval: it is published at once, and never goes into the inbox.
  if (own) return void await publishNow('own')
  const settings = moderationSettings(await r.moderation?.load())
  // The members of a restricted feed know each other: no approval, and no rating.
  if (approve && await r.commentFeeds!.autoApproves(job.target)) {
    const url = await publishNow('member')
    if (url && settings.notify) await notifyPublished(r, publishedItem(r, item, url))
    return
  }
  if (approve && r.moderation && moderationActive(settings) && (!sourceKey || settings.encrypted)) {
    const parent = await r.commentFeeds?.post(job.target)
    const rating = await moderateComment(r.moderation, settings, {
      text: visibleText(content.html), title, author: sanitizeText(post.author, 100), account: account == undefined ? undefined : `@${accountHost(account)}`,
      url: isCleanUrlString(post.url) ? post.url : undefined,
      links: [...new Set([...content.html.matchAll(/(?:href|src)="([^"]+)"/g)].map(m => m[1]!.replace(/&amp;/g, '&').replace(/&quot;/g, '"')))],
      postTitle: parent?.title, postUrl: parent?.url,
    }, r.now(), r.log)
    if (moderationApproves(settings, rating)) {
      const url = await publishNow('auto-approved', { safe: rating!.safe })
      // The owner sees it in the inbox, where they can reject it, unless they turned that off.
      if (url && settings.notify) await notifyPublished(r, publishedItem(r, item, url, rating!))
      return
    }
    if (rating) withModerationNote(item, rating)
  }
  try {
    await putInboxItem(r, item)
  } catch (e) {
    if (!(e instanceof InboxFull)) throw e
    return fail('moderation-unavailable', e.message)
  }
  await writeStatus(r, id, approve ? { status: 'pending' } : { status: 'success', pubDate: date })
  r.log('comment.delivered', { source, target: job.target, edit: !!(existing || published), approve })
}

/**
 * A reaction: `text`, one emoji, sets the reaction of the submission's account to the target, without it the
 * submission removes it. It always needs a socialspec account on the host of the author feed, which is its author, and
 * is never published or put into the inbox; the server counts it. A comment from the same item that waits for approval
 * (`waiting`) is replaced by it.
 */
async function processReaction(r: Receiver, job: Job, order: string[], post: Post, feed: Feed, text: string | undefined, waiting: boolean,
  fail: (code: string, text: string) => Promise<void>) {
  const account = post.account ?? feed.account
  if (account == undefined) return fail('socialspec-missing', 'A reaction needs a socialspec account.')
  const host = accountHost(account)
  if (host == undefined || host != urlHost(feed.url)) return fail('socialspec-mismatch', 'The socialspec account must be on the host of the author feed.')
  const reaction = text == undefined ? undefined : matchReaction(text, order)
  if (text != undefined && reaction == undefined) return fail('reaction-not-allowed', `The reactions here are ${order.join(' ')}.`)
  try {
    await r.commentFeeds!.react(job.target, host, reaction, job.source, order)
  } catch (e) {
    const x = refusal(e)
    if (!x) throw e
    return fail('target-gone', x.message)
  }
  if (waiting) await removeInboxItem(r, job.id!)
  await writeStatus(r, job.id!, reaction == undefined ? { status: 'deleted' } : { status: 'success', reaction })
  r.log(reaction == undefined ? 'reaction.removed' : 'reaction.counted', { source: job.source, target: job.target, account: `@${host}`, ...!job.sourceKey && { reaction } })
}
