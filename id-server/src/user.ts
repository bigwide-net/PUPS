import { DurableObject } from 'cloudflare:workers'
import {
  commentContent, dismissItem, dismissPage, FEATURES, inboxActionEndpoint, inboxKey, isOwnEndpoint, type Job, mentionEndpoint, MENTION_REL,
  newInbox, processQueue, type Receiver, SEND_PREFIX, splitRef, type Status,
} from 'pups-inbox'
import {
  IDENTITY_LOG_MS, IDENTITY_TOKEN_TTL, identityLink, type IdentityUse, isAudience, isCleanUrlString, JWKS_PATH, jwksResponse, newSigningKey, READ_TOKEN_TTL,
  sanitizeText, signIdentityToken, type SigningKey,
} from 'pups-ui'
import { config, type Config, type Env } from './config'
import { deliver, type Delivery, fail, iso, postFeed, type PostInput, type Profile, queueNamed, type Result } from './post'
import { route } from './routes'

/**
 * One id: a Durable Object per host (idFromName(host)), with SQLite storage. It keeps the profile, the posts (their
 * feed while they are online, then a stub for 30 days), the inbox (pups-inbox, PUPS Inbox), the queue of webmentions to
 * check and to send, and the key and the log of its identity tokens. Its alarm takes posts offline and works
 * through the queue.
 *
 * The Worker calls it over RPC for the API, and passes it the requests for the id's host: host-meta.json, the posts,
 * the webmention endpoint, the inbox actions and the JWK Set.
 */

/** After a post went offline, its stub (id and what it answers) lets replies that arrive later be verified. */
const STUB_KEEP_MS = 30 * 24 * 3600_000
/** Jobs per alarm: each fetches a few documents. */
const JOBS_PER_RUN = 20
const POST_PATH = /^\/posts\/([A-Za-z0-9_-]{16})$/

export type PostLimits = Pick<Config, 'postTtlMs' | 'maxPostChars' | 'postsPerHour'>
export type IdentityLimits = Pick<Config, 'identityClientId' | 'identityTokensPerMinute'>

export interface IdentityTokenResult {
  token: string
  audience: string
  read: boolean
  expiresAt: string
}

export interface PostResult {
  url: string
  source: string
  expiresAt: string
  delivery: Delivery
}

const randomId = () => btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(12)))).replace(/\+/g, '-').replace(/\//g, '_')

const json = (body: unknown, status = 200, headers: Record<string, string> = {}) =>
  new Response(JSON.stringify(body, null, 2), { status, headers: { 'content-type': 'application/json; charset=utf-8', ...headers } })
const notFound = () => json({ error: 'not_found', message: 'Not found' }, 404)

/**
 * fetch() for the documents the receiver and the delivery read. Requests to the hosts of ids go to the Worker's own
 * routing: a Worker's subrequests to its own zone don't reach it.
 */
export const fetchVia = (env: Env): typeof fetch => async (input, init) => {
  const req = new Request(input, init)
  const host = new URL(req.url).hostname.toLowerCase()
  return config(env).domains.some(d => host == d || host.endsWith(`.${d}`)) ? route(req, env) : fetch(req)
}

export class IdUser extends DurableObject<Env> {
  private sql: SqlStorage
  private ready = false

  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env)
    this.sql = ctx.storage.sql
  }

  private schema() {
    if (this.ready) return
    this.sql.exec(`
      CREATE TABLE IF NOT EXISTS kv (key TEXT PRIMARY KEY, value TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS posts (id TEXT PRIMARY KEY, feed TEXT, in_reply_to TEXT, created_at INTEGER NOT NULL,
        expires_at INTEGER NOT NULL, keep_until INTEGER NOT NULL);
      CREATE TABLE IF NOT EXISTS queue (key TEXT PRIMARY KEY, job TEXT NOT NULL, received_at INTEGER NOT NULL);
      CREATE TABLE IF NOT EXISTS statuses (id TEXT PRIMARY KEY, status TEXT NOT NULL, expires_at INTEGER NOT NULL);
      CREATE TABLE IF NOT EXISTS identity_log (at INTEGER NOT NULL, audience TEXT NOT NULL, read INTEGER NOT NULL);
      CREATE INDEX IF NOT EXISTS identity_log_at ON identity_log (at);`)
    this.ready = true
  }

  private one(query: string, ...bindings: unknown[]): Record<string, SqlStorageValue> | undefined {
    this.schema()
    return this.sql.exec(query, ...bindings).toArray()[0]
  }

  private kvGet = (key: string) => this.one('SELECT value FROM kv WHERE key = ?', key)?.value as string | undefined
  private kvSet = (key: string, value: string) =>
    void this.one('INSERT INTO kv (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value', key, value)

  // --- RPC: the API ------------------------------------------------------------------------

  profile(): Profile | undefined {
    // Requests for hosts that are no ids (anymore) must not create the tables.
    if (!this.ready && !this.sql.exec("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'kv'").toArray().length) return
    const p = this.kvGet('profile')
    return p ? JSON.parse(p) : undefined
  }

  /** The profile of an id that wasn't renamed away from this host. */
  private active(): Profile | undefined {
    const p = this.profile()
    return p?.retired ? undefined : p
  }

  /**
   * Sets up the id, with the inbox of its old host if it was renamed (retire()). The capability URLs in the inbox are
   * rewritten to this host and its key. `former` are the hosts of all its old names, which host-meta.json confirms.
   */
  async init(p: Profile, moved?: { host: string; inbox?: string; senders?: string[] }, former: string[] = []) {
    this.kvSet('profile', JSON.stringify(p))
    this.kvSet('former', JSON.stringify(former))
    if (moved?.senders?.length) this.kvSet('mention-senders', JSON.stringify(moved.senders))
    if (!moved?.inbox) return
    const secret = config(this.env).inboxSecret
    const [oldKey, newKey] = await Promise.all([inboxKey(`${secret}\n${moved.host}`), inboxKey(`${secret}\n${p.host}`)])
    this.kvSet('inbox', moved.inbox.replaceAll(`https://${moved.host}/pups/inbox/`, `https://${p.host}/pups/inbox/`).replaceAll(`key=${oldKey}`, `key=${newKey}`))
    this.kvSet('inbox-version', String(Number(this.kvGet('inbox-version') ?? 0) + 1))
  }

  setProfile(displayName: string, description: string) {
    const p = this.active()
    if (p) this.kvSet('profile', JSON.stringify({ ...p, displayName, description }))
  }

  /** Replaces the hosts of the id's old names. */
  setFormer(former: string[]) {
    if (this.active()) this.kvSet('former', JSON.stringify(former))
  }

  /** On the host of an old name: its redirect leads to `movedTo` from now on. */
  redirect(host: string, movedTo: string) {
    const p = this.profile() ?? { host, displayName: '', description: '', createdAt: Date.now() }
    this.kvSet('profile', JSON.stringify({ ...p, retired: true, movedTo }))
  }

  /**
   * The id moves to the host `movedTo`: returns its inbox and its senders of forwarded mentions, and keeps only the posts that are still online, until they expire,
   * and the mentions they still have to send. Its host answers
   * nothing else from now on but a host-meta.json that redirects to the new one; the alarm deletes the rest.
   */
  async retire(movedTo: string): Promise<{ host: string; inbox?: string; senders: string[] } | undefined> {
    const p = this.active()
    if (!p) return
    const inbox = this.kvGet('inbox'), senders = this.senders()
    this.kvSet('profile', JSON.stringify({ ...p, retired: true, movedTo }))
    // Its identity tokens end here too: without the link in host-meta.json, no server finds the key any more.
    this.one("DELETE FROM kv WHERE key IN ('inbox', 'inbox-version', 'identity-key', 'mention-senders', 'former')")
    this.one('DELETE FROM identity_log')
    this.one('DELETE FROM queue WHERE substr(key, 1, length(?)) != ?', SEND_PREFIX, SEND_PREFIX)
    this.one('DELETE FROM posts WHERE feed IS NULL OR expires_at <= ?', Date.now())
    this.one('UPDATE posts SET keep_until = expires_at')
    await this.schedule()
    return { host: p.host, inbox, senders }
  }

  /** Deletes everything: the host answers 404 from now on. */
  async wipe() {
    await this.ctx.storage.deleteAlarm()
    await this.ctx.storage.deleteAll()
    this.ready = false
  }

  /** Publishes and delivers a post, with the Worker's limits (config.ts). */
  async post(input: PostInput, c: PostLimits): Promise<Result<PostResult>> {
    const p = this.active()
    if (!p) return fail(404, 'not_found', 'No such id')
    const now = Date.now()
    const { target } = input
    if (!isCleanUrlString(target) || !/^https?:\/\/[^/?#]+/i.test(target)) return fail(400, 'invalid_target', 'target must be an absolute http(s) URL')
    if (new URL(target).hostname.toLowerCase() == p.host) return fail(400, 'invalid_target', 'An id can\'t post to itself')
    if (c.postsPerHour && Number(this.one('SELECT COUNT(*) AS n FROM posts WHERE created_at > ?', now - 3600_000)?.n) >= c.postsPerHour)
      return fail(429, 'too_many_posts', `At most ${c.postsPerHour} posts per hour`)
    const title = input.title == undefined ? undefined : sanitizeText(input.title, 300)
    const content = commentContent({ markdown: input.markdown }, {
      ...Object.fromEntries(FEATURES.map(f => [f, true])), urlAutoLinking: true, minLength: 1, maxLength: c.maxPostChars,
    })
    if (!content.ok) return fail(422, 'invalid_content', content.text)
    const id = randomId(), url = `https://${p.host}/posts/${id}`, source = `${url}#${id}`
    const feed = postFeed(p, url, id, { html: content.html, markdown: content.markdown ?? '', title, target }, now)
    const inReplyTo = feed.items[0]!._source.inReplyTo
    this.one('INSERT INTO posts (id, feed, in_reply_to, created_at, expires_at, keep_until) VALUES (?, ?, ?, ?, ?, ?)',
      id, JSON.stringify(feed), inReplyTo ?? null, now, now + c.postTtlMs, now + c.postTtlMs + STUB_KEEP_MS)
    const r = await this.receiver(p)
    const d = await deliver(r, source, target)
    if (!d.ok) {
      this.one('DELETE FROM posts WHERE id = ?', id)
      return d
    }
    if (d.value.protocol == 'mention') await queueNamed(r, source, feed.items[0]!, target)
    await this.schedule()
    return { ok: true, value: { url, source, expiresAt: iso(now + c.postTtlMs), delivery: d.value } }
  }

  // --- Identity tokens ------------------------------------------------------------

  private storedKey(): SigningKey | undefined {
    const k = this.kvGet('identity-key')
    return k ? JSON.parse(k) : undefined
  }

  /** The key that signs the id's identity tokens, made with the first token. It never leaves this object but to sign. */
  private async signingKey(): Promise<SigningKey> {
    const key = this.storedKey() ?? await newSigningKey()
    // Another request may have made one meanwhile: the first one counts.
    const stored = this.storedKey()
    if (stored) return stored
    this.kvSet('identity-key', JSON.stringify(key))
    return key
  }

  /**
   * An identity token: proves to `audience`, the origin of another site, that the user of this id acts there. With
   * `read`, a read token, which lives a day and is good only for fetching feeds. Every token is logged for 30 days.
   */
  async identityToken(audience: string, read: boolean, c: IdentityLimits): Promise<Result<IdentityTokenResult>> {
    const p = this.active()
    if (!p) return fail(404, 'not_found', 'No such id')
    if (!isAudience(audience)) return fail(400, 'invalid_audience', 'audience must be one https origin, such as https://polls.example.com, without a path')
    const now = Date.now()
    if (c.identityTokensPerMinute && Number(this.one('SELECT COUNT(*) AS n FROM identity_log WHERE at > ?', now - 60_000)?.n) >= c.identityTokensPerMinute)
      return fail(429, 'too_many_tokens', `At most ${c.identityTokensPerMinute} identity tokens per minute`)
    this.one('DELETE FROM identity_log WHERE at <= ?', now - IDENTITY_LOG_MS)
    this.one('INSERT INTO identity_log (at, audience, read) VALUES (?, ?, ?)', now, audience, read ? 1 : 0)
    const issuer = `https://${p.host}`
    const token = await signIdentityToken(await this.signingKey(), { iss: issuer, sub: `${issuer}/`, aud: audience, client_id: c.identityClientId }, read, now)
    return { ok: true, value: { token, audience, read, expiresAt: iso(now + (read ? READ_TOKEN_TTL : IDENTITY_TOKEN_TTL) * 1000) } }
  }

  /** Where the id acted, from the log: per audience, how often (`reads` of them read tokens) and when last, the latest first. */
  identityUses(): IdentityUse[] {
    this.schema()
    return this.sql.exec(`SELECT audience, COUNT(*) AS count, SUM(read) AS reads, MAX(at) AS last FROM identity_log WHERE at > ?
      GROUP BY audience ORDER BY last DESC, audience`, Date.now() - IDENTITY_LOG_MS).toArray() as unknown as IdentityUse[]
  }

  /** The inbox (PUPS Inbox), also before anything arrived. */
  async inbox(): Promise<Record<string, unknown> | undefined> {
    const p = this.active()
    if (!p) return
    const r = await this.receiver(p)
    const text = (await r.inbox!.read()).text
    const feed = text ? JSON.parse(text) : newInbox(r)
    // pups-inbox points it at the owner pages of PUPS, which ids don't have.
    delete feed.home_page_url
    return feed
  }

  /** Removes an item from the inbox; false if it isn't there. */
  async dismiss(id: string): Promise<boolean> {
    const p = this.active()
    return !!p && dismissItem(await this.receiver(p), id, 'api')
  }

  private senders = (): string[] => JSON.parse(this.kvGet('mention-senders') ?? '[]')

  /**
   * The hosts whose forwarded mentions (Mentions "Forwarded mentions") the id accepts, such as an organization's domain
   * that forwards the mentions of its people; [] at first. Undefined if there is no id.
   */
  mentionSenders(): string[] | undefined {
    return this.active() && this.senders()
  }

  /** Replaces the list of senders, checked by the API; undefined if there is no id. */
  setMentionSenders(senders: string[]): string[] | undefined {
    if (!this.active()) return
    this.kvSet('mention-senders', JSON.stringify(senders))
    return senders
  }

  // --- Requests for the id's host ----------------------------------------------------------

  async fetch(req: Request): Promise<Response> {
    const url = new URL(req.url)
    const p = this.profile()
    if (!p || p.host != url.hostname.toLowerCase()) return notFound()
    const path = url.pathname
    const read = req.method == 'GET' || req.method == 'HEAD'
    const post = POST_PATH.exec(path)
    if (post) return read ? this.servePost(post[1]!) : json({ error: 'method_not_allowed' }, 405)
    const meta = path == '/.well-known/host-meta.json'
    if (p.retired && !(meta && p.movedTo)) return notFound()
    if (meta)
      return read ? json(p.retired ? this.redirectMeta(p) : this.hostMeta(p), 200, { 'cache-control': 'public, max-age=300' }) : json({ error: 'method_not_allowed' }, 405)
    if (path == '/pups/mention') {
      const res = await mentionEndpoint(req, await this.receiver(p))
      if (res?.status == 202) await this.schedule()
      return res ?? notFound()
    }
    if (path == '/pups/inbox/action') return inboxActionEndpoint(req, await this.receiver(p))
    if (path == '/pups/inbox/dismiss') return dismissPage(req, await this.receiver(p), p.host)
    // Empty until the id got its first token: a key is made only for ids that use one.
    if (path == JWKS_PATH) return jwksResponse(req.method, [this.storedKey()].filter(k => !!k))
    return notFound()
  }

  /**
   * host-meta.json: the webmention endpoint (Mentions "Discovery"), the keys of the id's identity tokens with their
   * issuer (Identity Tokens "Announcing the keys"), the name and the short description (Site Profiles "Site
   * properties"), and the hosts of old names (Site Profiles "Redirecting a profile").
   */
  private hostMeta(p: Profile) {
    const former: string[] = JSON.parse(this.kvGet('former') ?? '[]')
    return {
      links: [
        { rel: MENTION_REL, href: `https://${p.host}/pups/mention` }, identityLink(`https://${p.host}`),
        ...former.map(h => ({ rel: 'https://bigwide.net/ns/former-profile', href: `https://${h}/` })),
      ],
      properties: { 'https://bigwide.net/ns/name': p.displayName, ...p.description && { 'https://bigwide.net/ns/summary': p.description } },
    }
  }

  /** host-meta.json of an old name: only where the profile is now. No endpoint and no keys: the old name is no id. */
  private redirectMeta = (p: Profile) => ({ properties: { 'https://bigwide.net/ns/redirect-profile': `https://${p.movedTo}/` } })

  private servePost(id: string): Response {
    const row = this.one('SELECT feed, expires_at FROM posts WHERE id = ?', id)
    if (!row) return notFound()
    if (row.feed == null || Number(row.expires_at) <= Date.now()) return json({ error: 'gone', message: 'This post is no longer online' }, 410)
    return new Response(row.feed as string, { headers: { 'content-type': 'application/feed+json; charset=utf-8', 'cache-control': 'public, max-age=60' } })
  }

  /** A post's feed for the receiver: while it is online the feed, then the stub, so that replies to it can be verified. */
  private ownFeed(id: string): string | undefined {
    const row = this.one('SELECT feed, in_reply_to, expires_at, keep_until FROM posts WHERE id = ?', id)
    if (!row) return
    if (row.feed != null && Number(row.expires_at) > Date.now()) return row.feed as string
    if (Number(row.keep_until) <= Date.now()) return
    return JSON.stringify({
      version: 'https://jsonfeed.org/version/1.1', title: this.profile()?.displayName ?? '',
      items: [{ id, ...row.in_reply_to != null && { _source: { inReplyTo: row.in_reply_to } } }],
    })
  }

  // --- The receiver (pups-inbox) and the alarm ---------------------------------------------

  private async receiver(p: Profile): Promise<Receiver> {
    const c = config(this.env)
    if (!c.inboxSecret) throw new Error('INBOX_SECRET is not set')
    const base = `https://${p.host}`
    return {
      base, ownerHost: p.host, me: `${base}/`, mentions: true, comments: false, maxUploadBytes: 1024 * 1024,
      key: await inboxKey(`${c.inboxSecret}\n${p.host}`), now: () => Date.now(), senders: async () => this.senders(),
      inbox: {
        read: async () => ({ text: this.kvGet('inbox'), version: this.kvGet('inbox-version') }),
        // Synchronous between the check and the write, so nothing comes in between.
        write: async (text, version) => {
          const current = this.kvGet('inbox-version')
          if (current != version) return false
          this.kvSet('inbox', text)
          this.kvSet('inbox-version', String(Number(current ?? 0) + 1))
          return true
        },
      },
      feeds: {
        ownerPath: url => {
          const u = new URL(splitRef(url)[0])
          return u.protocol == 'https:' && u.hostname.toLowerCase() == p.host && !u.search && POST_PATH.test(u.pathname) ? u.pathname : undefined
        },
        readOwnerFile: async path => this.ownFeed(path.slice('/posts/'.length)),
        fetch: fetchVia(this.env),
        isOwnEndpoint: url => isOwnEndpoint(url, base),
      },
      queue: {
        get: async key => {
          const job = this.one('SELECT job FROM queue WHERE key = ?', key)?.job
          return job ? JSON.parse(job as string) as Job : undefined
        },
        put: async (key, job) => void this.one(`INSERT INTO queue (key, job, received_at) VALUES (?, ?, ?)
          ON CONFLICT (key) DO UPDATE SET job = excluded.job, received_at = excluded.received_at`, key, JSON.stringify(job), job.receivedAt),
        delete: async key => void this.one('DELETE FROM queue WHERE key = ?', key),
        count: async (prefix = '') => Number(this.one('SELECT COUNT(*) AS n FROM queue WHERE substr(key, 1, length(?)) = ?', prefix, prefix)?.n ?? 0),
        oldest: async () => {
          const row = this.one('SELECT key, job FROM queue ORDER BY received_at, key LIMIT 1')
          return row && { key: row.key as string, job: JSON.parse(row.job as string) as Job }
        },
      },
      statuses: {
        put: async (id, status, expiresAt) => void this.one(`INSERT INTO statuses (id, status, expires_at) VALUES (?, ?, ?)
          ON CONFLICT (id) DO UPDATE SET status = excluded.status, expires_at = excluded.expires_at`, id, JSON.stringify(status), expiresAt),
        get: async id => {
          const status = this.one('SELECT status FROM statuses WHERE id = ? AND expires_at >= ?', id, Date.now())?.status
          return status ? JSON.parse(status as string) as Status : undefined
        },
      },
      log: (event, data) => console.log(p.host, event, JSON.stringify(data ?? {})),
    }
  }

  /** The alarm at the next thing to do: a post to take offline, a stub to drop, a job in the queue. */
  private async schedule() {
    const now = Date.now()
    const times = [
      this.one('SELECT MIN(expires_at) AS t FROM posts WHERE feed IS NOT NULL')?.t,
      this.one('SELECT MIN(keep_until) AS t FROM posts')?.t,
      ...this.sql.exec('SELECT job FROM queue').toArray().map(row => (JSON.parse(row.job as string) as Job).due ?? now),
    ].filter(t => t != null).map(Number)
    // Of a retired id, only the redirect is left when its last post went offline and its last mention was sent.
    if (!times.length) return this.ctx.storage.deleteAlarm()
    await this.ctx.storage.setAlarm(Math.max(Math.min(...times), now))
  }

  async alarm() {
    const p = this.profile()
    if (!p) return
    const now = Date.now()
    this.one('UPDATE posts SET feed = NULL WHERE feed IS NOT NULL AND expires_at <= ?', now)
    this.one('DELETE FROM posts WHERE keep_until <= ?', now)
    this.one('DELETE FROM statuses WHERE expires_at < ?', now)
    this.one('DELETE FROM identity_log WHERE at <= ?', now - IDENTITY_LOG_MS)
    try {
      if (this.one('SELECT 1 AS x FROM queue LIMIT 1')) await processQueue(await this.receiver(p), { maxJobs: JOBS_PER_RUN })
    } catch (e) {
      console.error(p.host, 'queue', e)
    }
    await this.schedule()
  }
}
