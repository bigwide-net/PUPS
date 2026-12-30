import { isRefId, isSenderHost, readLimited } from 'pups-inbox'
import { sanitizeText } from 'pups-ui'
import { type Config, type Env, userOf } from './config'
import { deleteUser, formerHosts, insertUser, movedTo, releaseFormer, renameUser, updateUser, userById, type UserRow } from './directory'
import { ApiError } from './errors'
import { checkName, checkProfile, type ProfileRefusal, type Refusal } from './names'
import { iso } from './post'

/**
 * The internal REST API for the Downread backend, at https://<domain>/api/v1/, with `Authorization: Bearer <token>`
 * (API_TOKENS). JSON in and out; errors are `{"error", "message"}`. See the README for the endpoints.
 */

const json = (body: unknown, status = 200, headers: Record<string, string> = {}) =>
  new Response(status == 204 ? null : JSON.stringify(body, null, 2), {
    status, headers: { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store', ...headers },
  })

const MAX_DISPLAY_NAME = 100
const MAX_DESCRIPTION = 300
const MAX_USER_ID = 128
const MAX_SENDERS = 100

/** Whether the request carries one of the tokens; compared in constant time. */
function authorized(req: Request, tokens: string[]): boolean {
  const m = /^Bearer\s+(\S+)$/i.exec(req.headers.get('authorization') ?? '')
  if (!m) return false
  const given = new TextEncoder().encode(m[1])
  let ok = false
  for (const token of tokens) {
    const t = new TextEncoder().encode(token)
    let diff = given.length ^ t.length
    for (let i = 0; i < t.length; i++) diff |= t[i]! ^ (given[i] ?? 0)
    ok = ok || !diff
  }
  return ok
}

/** The JSON body; undefined if it isn't JSON. */
async function jsonBody(req: Request): Promise<unknown> {
  const bytes = await readLimited(req.body, 64 * 1024)
  if (!bytes) throw new ApiError(413, 'too_large', 'The request body is too large')
  try {
    return JSON.parse(new TextDecoder().decode(bytes))
  } catch {}
}

async function body(req: Request): Promise<Record<string, unknown>> {
  const j = await jsonBody(req)
  if (!j || typeof j != 'object' || Array.isArray(j)) throw new ApiError(400, 'invalid_request', 'The body must be a JSON object')
  return j as Record<string, unknown>
}

/** A text field: cleaned of control and invisible characters, at most `max` characters. */
function text(v: unknown, name: string, max: number, required: boolean): string | undefined {
  if (v == undefined && !required) return
  const s = typeof v == 'string' ? sanitizeText(v, max + 1) : undefined
  if (!s && required) throw new ApiError(400, 'invalid_request', `${name} is required`)
  if (s && [...s].length > max) throw new ApiError(400, 'invalid_request', `${name} has more than ${max} characters`)
  return s ?? ''
}

function userIdOf(v: unknown): string {
  const id = typeof v == 'number' && Number.isSafeInteger(v) ? String(v) : v
  // Downread's ids, as its validateId() allows them
  if (typeof id != 'string' || id.length > MAX_USER_ID || !/^[A-Za-z0-9_.:$-]+$/.test(id))
    throw new ApiError(400, 'invalid_request', `userId must be 1 to ${MAX_USER_ID} letters, digits and _ . : $ -`)
  return id
}

function domainOf(v: unknown, c: Config): string {
  if (v == undefined || v == '') return c.domains[0]!
  const d = typeof v == 'string' ? v.toLowerCase() : ''
  if (!c.domains.includes(d)) throw new ApiError(400, 'invalid_domain', `domain must be one of ${c.domains.join(', ')}`)
  return d
}

const user = (u: UserRow, c: Config) => ({
  userId: u.user_id, name: u.name, domain: u.domain, host: u.host, displayName: u.display_name, description: u.description,
  createdAt: iso(u.created_at),
  ...u.renamed_at != null && { renamedAt: iso(u.renamed_at), nextRenameAt: iso(u.renamed_at + c.renameIntervalMs) },
})

const NAME_SHAPE = /^[a-z0-9-]{1,63}$/
const nameOf = (v: unknown) => typeof v == 'string' ? v.trim().toLowerCase() : ''

/** A name that can't be registered, as an error of POST /users and /rename. */
function refuse(r: Refusal | undefined) {
  if (!r) return
  if (r.reason == 'taken') throw new ApiError(409, 'name_taken', r.message)
  if (r.reason == 'refused') throw new ApiError(422, 'refused_name', r.message, { category: r.category })
  throw new ApiError(400, r.reason == 'reserved' ? 'reserved_name' : 'invalid_name', r.message)
}

/**
 * A profile that can't be published: a refused name as POST /users and /rename refuse names (refused_name), the other
 * texts as refused_content with the field. Only one text is named, even if more are wrong.
 */
function refuseProfile(r: ProfileRefusal | undefined) {
  if (!r) return
  if (r.field == 'name') throw new ApiError(422, 'refused_name', r.message, { category: r.category })
  throw new ApiError(422, 'refused_content', r.message, { field: r.field, category: r.category })
}

const stub = userOf

async function existing(env: Env, userId: string): Promise<UserRow> {
  const u = await userById(env.DIRECTORY, userId)
  if (!u) throw new ApiError(404, 'not_found', 'This user has no id')
  return u
}

/** GET /names/<name>?userId=…&domain=…: can the name be registered? */
async function nameCheck(name: string, url: URL, env: Env, c: Config) {
  const domain = domainOf(url.searchParams.get('domain') ?? undefined, c)
  const userId = url.searchParams.has('userId') ? userIdOf(url.searchParams.get('userId')) : undefined
  const r = await checkName(name, domain, userId, env, c)
  // A name is echoed only if it could be one, so the answer never carries arbitrary input.
  return json({ ...NAME_SHAPE.test(name) && { name, host: `${name}.${domain}` }, available: !r, ...r })
}

/** POST /users: registers an id. */
async function register(req: Request, env: Env, c: Config) {
  const b = await body(req)
  const userId = userIdOf(b.userId)
  const displayName = text(b.displayName, 'displayName', MAX_DISPLAY_NAME, true)!
  const description = text(b.description, 'description', MAX_DESCRIPTION, false) ?? ''
  const domain = domainOf(b.domain, c)
  const name = nameOf(b.name)
  const host = `${name}.${domain}`
  if (await userById(env.DIRECTORY, userId)) throw new ApiError(409, 'user_exists', 'This user has an id already')
  refuse(await checkName(name, domain, userId, env, c, false))
  refuseProfile(await checkProfile({ name, displayName, description }, domain, userId, env, c))
  const row = { host, name, domain, user_id: userId, display_name: displayName, description, created_at: Date.now() }
  const heir = await movedTo(env.DIRECTORY, host)
  const refused = await insertUser(env.DIRECTORY, row)
  if (refused) throw new ApiError(409, refused, refused == 'name_taken' ? 'This name is taken' : 'This user has an id already')
  await stub(env, host).init({ host, displayName, description, createdAt: row.created_at })
  if (heir) await stub(env, heir).setFormer(await formerHosts(env.DIRECTORY, heir))
  return json(user({ ...row, deleted_at: null, renamed_at: null, moved_to: null }, c), 201)
}

/**
 * POST /users/<userId>/rename: gives the id a new name, at most once per RENAME_INTERVAL_DAYS. The inbox moves along;
 * the old name stays taken like that of a deleted id, and its host serves only the posts that are still online, and a
 * redirect to the new one (Site Profiles "Moving to another domain"), as do the hosts of all earlier names.
 */
async function rename(req: Request, u: UserRow, env: Env, c: Config) {
  const b = await body(req)
  const now = Date.now()
  if (u.renamed_at != null && now < u.renamed_at + c.renameIntervalMs)
    throw new ApiError(429, 'rename_too_soon', `An id can be renamed once in ${Math.round(c.renameIntervalMs / 86400_000)} days`,
      { nextRenameAt: iso(u.renamed_at + c.renameIntervalMs) })
  const domain = domainOf(b.domain ?? (c.domains.includes(u.domain) ? u.domain : undefined), c)
  const name = nameOf(b.name)
  const host = `${name}.${domain}`
  if (host == u.host) throw new ApiError(400, 'same_name', 'This is the name of the id already')
  refuse(await checkName(name, domain, u.user_id, env, c, false))
  refuseProfile(await checkProfile({ name, displayName: u.display_name, description: u.description }, domain, u.user_id, env, c))
  const row = {
    host, name, domain, user_id: u.user_id, display_name: u.display_name, description: u.description, created_at: u.created_at, renamed_at: now,
  }
  const heir = await movedTo(env.DIRECTORY, host)
  const refused = await renameUser(env.DIRECTORY, u, row)
  if (refused) throw new ApiError(409, refused, refused == 'name_taken' ? 'This name is taken' : 'This user has an id already')
  const former = await formerHosts(env.DIRECTORY, host)
  const moved = await stub(env, u.host).retire(host)
  await stub(env, host).init({ host, displayName: u.display_name, description: u.description, createdAt: u.created_at }, moved, former)
  // The new host confirms the move by now. Earlier names lead straight to it, so that no chain gets too long to follow.
  await Promise.all(former.filter(h => h != u.host).map(h => stub(env, h).redirect(h, host)))
  // The name was released by an id that moved on: it isn't a former name of that id any more.
  if (heir && heir != u.host) await stub(env, heir).setFormer(await formerHosts(env.DIRECTORY, heir))
  return json(user({ ...row, deleted_at: null, moved_to: null }, c))
}

async function change(req: Request, u: UserRow, env: Env, c: Config) {
  const b = await body(req)
  const displayName = text(b.displayName, 'displayName', MAX_DISPLAY_NAME, false) || u.display_name
  const description = text(b.description, 'description', MAX_DESCRIPTION, false) ?? u.description
  if (displayName != u.display_name || description != u.description)
    refuseProfile(await checkProfile({ name: u.name, displayName, description }, u.domain, u.user_id, env, c))
  const row = await updateUser(env.DIRECTORY, u.user_id, displayName, description)
  if (!row) throw new ApiError(404, 'not_found', 'This user has no id')
  await stub(env, u.host).setProfile(displayName, description)
  return json(user(row, c))
}

async function post(req: Request, u: UserRow, env: Env, c: Config) {
  const b = await body(req)
  if (typeof b.markdown != 'string') throw new ApiError(400, 'invalid_request', 'markdown is required')
  if (typeof b.target != 'string') throw new ApiError(400, 'invalid_request', 'target is required')
  if (b.title != undefined && typeof b.title != 'string') throw new ApiError(400, 'invalid_request', 'title must be a string')
  const input = { markdown: b.markdown, target: b.target, ...typeof b.title == 'string' && { title: b.title } }
  const r = await stub(env, u.host).post(input, { postTtlMs: c.postTtlMs, maxPostChars: c.maxPostChars, postsPerHour: c.postsPerHour })
  if (!r.ok) return json({ error: r.error, message: r.message, ...r.delivery && { delivery: r.delivery } }, r.status)
  return json(r.value, 201)
}

/**
 * POST /users/<userId>/identity-tokens: an identity token with which Downread acts as the user at `audience`,
 * the origin of another site; with `read`, a read token for fetching feeds there.
 */
async function identityToken(req: Request, u: UserRow, env: Env, c: Config) {
  const b = await body(req)
  if (typeof b.audience != 'string') throw new ApiError(400, 'invalid_request', 'audience is required')
  if (b.read != undefined && typeof b.read != 'boolean') throw new ApiError(400, 'invalid_request', 'read must be true or false')
  const r = await stub(env, u.host).identityToken(b.audience, b.read == true, { identityClientId: c.identityClientId, identityTokensPerMinute: c.identityTokensPerMinute })
  if (!r.ok) return json({ error: r.error, message: r.message }, r.status, r.status == 429 ? { 'retry-after': '60' } : {})
  return json(r.value)
}

/** GET /users/<userId>/identity-tokens: where the id acted in the last 30 days, from the log of its tokens. */
async function identityUses(u: UserRow, env: Env) {
  const uses = await stub(env, u.host).identityUses()
  return json({ uses: uses.map(x => ({ audience: x.audience, count: x.count, reads: x.reads, last: iso(x.last) })) })
}

/**
 * GET and PUT /users/<userId>/mention-senders: the hosts whose forwarded mentions (Mentions "Forwarded mentions") the
 * id accepts. PUT replaces the list with a JSON array of at most 100 distinct host names.
 */
async function mentionSenders(req: Request, u: UserRow, env: Env) {
  const id = stub(env, u.host)
  let senders
  if (req.method == 'PUT') {
    const list = await jsonBody(req)
    if (!Array.isArray(list) || !list.every(isSenderHost))
      throw new ApiError(400, 'invalid_request', 'The body must be a JSON array of host names, such as ["example.com"]: lowercase, without port')
    if (list.length > MAX_SENDERS) throw new ApiError(400, 'invalid_request', `At most ${MAX_SENDERS} senders`)
    if (new Set(list).size != list.length) throw new ApiError(400, 'invalid_request', 'The senders must be distinct')
    senders = await id.setMentionSenders(list)
  } else senders = await id.mentionSenders()
  if (!senders) throw new ApiError(404, 'not_found', 'This user has no id')
  return json(senders)
}

async function dispatch(req: Request, parts: string[], env: Env, c: Config, url: URL): Promise<Response> {
  const m = req.method
  const wrong = (allow: string) => json({ error: 'method_not_allowed', message: 'Method not allowed' }, 405, { allow })
  if (parts[0] == 'names' && parts.length == 2)
    return m == 'GET' ? nameCheck(nameOf(parts[1]), url, env, c) : wrong('GET')
  if (parts[0] != 'users') return json({ error: 'not_found', message: 'Not found' }, 404)
  if (parts.length == 1) return m == 'POST' ? register(req, env, c) : wrong('POST')
  const userId = userIdOf(parts[1])
  const rest = parts.slice(2).join('/')
  if (!rest) {
    if (m == 'GET') return json(user(await existing(env, userId), c))
    if (m == 'PATCH') return change(req, await existing(env, userId), env, c)
    if (m == 'DELETE') {
      const host = await deleteUser(env.DIRECTORY, userId)
      if (!host) throw new ApiError(404, 'not_found', 'This user has no id')
      await Promise.all([host, ...await releaseFormer(env.DIRECTORY, host)].map(h => stub(env, h).wipe()))
      return json(undefined, 204)
    }
    return wrong('GET, PATCH, DELETE')
  }
  if (rest == 'rename') return m == 'POST' ? rename(req, await existing(env, userId), env, c) : wrong('POST')
  if (rest == 'posts') return m == 'POST' ? post(req, await existing(env, userId), env, c) : wrong('POST')
  if (rest == 'identity-tokens') {
    if (m == 'POST') return identityToken(req, await existing(env, userId), env, c)
    return m == 'GET' ? identityUses(await existing(env, userId), env) : wrong('GET, POST')
  }
  if (rest == 'mention-senders')
    return m == 'GET' || m == 'PUT' ? mentionSenders(req, await existing(env, userId), env) : wrong('GET, PUT')
  if (rest == 'inbox') {
    if (m != 'GET') return wrong('GET')
    const feed = await stub(env, (await existing(env, userId)).host).inbox()
    if (!feed) throw new ApiError(404, 'not_found', 'This user has no id')
    return json(feed, 200, { 'content-type': 'application/feed+json; charset=utf-8' })
  }
  if (rest == 'inbox/dismiss') {
    if (m != 'POST') return wrong('POST')
    const u = await existing(env, userId)
    const id = (await body(req)).id
    if (!isRefId(id)) throw new ApiError(400, 'invalid_request', 'id is missing or invalid')
    if (!await stub(env, u.host).dismiss(id)) throw new ApiError(404, 'not_found', 'The item is not in the inbox')
    return json({})
  }
  return json({ error: 'not_found', message: 'Not found' }, 404)
}

export async function api(req: Request, url: URL, env: Env, c: Config): Promise<Response> {
  if (!url.pathname.startsWith('/api/v1/')) return json({ error: 'not_found', message: 'Not found' }, 404)
  if (!c.tokens.length) return json({ error: 'not_configured', message: 'API_TOKENS is not set' }, 503)
  if (!authorized(req, c.tokens)) return json({ error: 'unauthorized', message: 'A valid bearer token is required' }, 401, { 'www-authenticate': 'Bearer' })
  try {
    let parts
    try {
      parts = url.pathname.slice('/api/v1/'.length).split('/').map(decodeURIComponent)
    } catch {
      throw new ApiError(400, 'invalid_request', 'Invalid path')
    }
    return await dispatch(req, parts, env, c, url)
  } catch (e) {
    if (e instanceof ApiError) return json({ error: e.code, message: e.message, ...e.extra }, e.status, e.headers)
    throw e
  }
}
