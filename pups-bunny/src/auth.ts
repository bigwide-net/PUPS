import {
  authenticationOptions, CHALLENGE_TTL, type ChallengePurpose, type ChallengeStore, hashToken, parsePasskeyResponse, type RelyingParty, randomToken,
  registrationOptions, sign, verify, verifyAssertion, verifyPassword, verifyRegistration,
} from 'pups-core'
import { type Env, type Settings, store } from './settings'
import type { Passkey } from './state'

/**
 * Owner authentication. In same-domain mode the server never sets a cookie: a page session
 * held by owner.js, or a passkey assertion or the password with every request. In auth
 * subdomain mode an owner session cookie exists. Either session is enough for viewing; every
 * change needs a fresh credential.
 */

const PASSKEY_ONLY = 'Confirm with your passkey. The password works only while you have no passkey.'
const SESSION_COOKIE = '__Host-pups_session'

/** The passkeys belong to the owner's domain; the ceremonies run on the pages at the issuer. */
const relyingParty = (s: Settings): RelyingParty => ({ id: s.rpId, name: `PUPS ${s.ownerHost}`, origin: s.issuer })

/**
 * WebAuthn challenges are signed values, not stored rows: `{t, purpose, nonce, exp}` signed
 * with the server secret. A challenge is single-use through its nonce.
 */
interface Challenge {
  t: 'webauthn'
  purpose: ChallengePurpose
  nonce: string
  exp: number
}

const challenges = (env: Env): ChallengeStore => ({
  issue: async purpose =>
    sign({ t: 'webauthn', purpose, nonce: randomToken(16), exp: Date.now() + CHALLENGE_TTL } satisfies Challenge, await store(env).secret()),
  async take(challenge, purpose) {
    const db = store(env)
    const c = await verify<Challenge>(challenge, await db.secret())
    return c?.t == 'webauthn' && c.purpose == purpose && await db.useNonce(c.nonce, CHALLENGE_TTL)
  },
})

/** Request options for a passkey assertion, or undefined if the owner has no passkey. */
export async function passkeyGetOptions(s: Settings, env: Env): Promise<object | undefined> {
  const owner = await store(env).owner()
  return authenticationOptions(relyingParty(s), owner?.passkeys ?? [], challenges(env))
}

export const passkeyCreateOptions = (s: Settings, env: Env, existing: Passkey[] = []): Promise<object> =>
  registrationOptions(relyingParty(s), { name: s.ownerHost, displayName: s.ownerHost }, existing, challenges(env))

/** Verifies a passkey registration from the setup page. Returns the new passkey or an error. */
export const verifyPasskeyRegistration = (json: string, s: Settings, env: Env): Promise<Passkey | string> =>
  verifyRegistration(json, relyingParty(s), challenges(env))

/**
 * Verifies a fresh owner credential from a form: a passkey assertion (field `passkey`) or
 * the password (field `password`). While the owner has a passkey, the password is not
 * accepted: it is kept for the day the passkeys are lost and removed (RFC-6 "Owner
 * authentication"). Failed attempts are rate-limited. Returns null on success, otherwise an
 * error message.
 */
export async function verifyCredential(form: FormData, s: Settings, env: Env): Promise<string | null> {
  const db = store(env)
  const delay = await db.loginDelay()
  if (delay) return `Too many failed attempts. Try again in ${Math.ceil(delay / 60_000)} minute(s).`
  const owner = await db.owner()
  if (!owner) return 'No owner is set up'
  const passkey = form.get('passkey')
  const password = form.get('password')
  let ok = false
  if (typeof passkey == 'string' && passkey) {
    const response = parsePasskeyResponse(passkey)
    if (!response) return 'Invalid passkey response'
    const v = await verifyAssertion(response, relyingParty(s), owner.passkeys, challenges(env))
    if (v) {
      ok = true
      await db.updatePasskeyCounter(v.passkey.id, v.counter)
    }
  } else if (typeof password == 'string' && password) {
    if (owner.passkeys.length) return PASSKEY_ONLY
    ok = !!owner.passwordHash && await verifyPassword(password, owner.passwordHash)
  } else return 'Please confirm with your passkey or password.'
  if (!ok) {
    await db.loginFailed()
    return 'The confirmation failed.'
  }
  await db.loginSucceeded()
  return null
}

// --- Sessions (auth subdomain mode only) ----------------------------------------------

function cookie(req: Request, name: string): string | undefined {
  const header = req.headers.get('cookie') ?? ''
  if (header.length > 4096) return
  for (const part of header.split(';')) {
    const [k, ...v] = part.trim().split('=')
    if (k == name) return v.join('=')
  }
}

/** The hashed owner session ID, if the request has a valid session. Never in same-domain mode. */
export async function session(req: Request, s: Settings, env: Env): Promise<string | null> {
  if (!s.subdomainMode) return null
  const id = cookie(req, SESSION_COOKIE)
  if (!id) return null
  const hash = await hashToken(id)
  return await store(env).sessionValid(hash) ? hash : null
}

/** Creates a session and returns its Set-Cookie header. */
export async function createSession(s: Settings, env: Env): Promise<string> {
  if (!s.subdomainMode) throw new Error('Sessions exist only in auth subdomain mode')
  const id = randomToken()
  await store(env).createSession(await hashToken(id))
  return `${SESSION_COOKIE}=${id}; Path=/; Secure; HttpOnly; SameSite=Lax; Max-Age=${30 * 24 * 3600}`
}

export async function endSession(req: Request, env: Env): Promise<string> {
  const id = cookie(req, SESSION_COOKIE)
  if (id) await store(env).deleteSession(await hashToken(id))
  return `${SESSION_COOKIE}=; Path=/; Secure; HttpOnly; SameSite=Lax; Max-Age=0`
}

// --- Page sessions (same-domain mode only) ----------------------------------------------

/** The header in which owner.js sends its page session, or `new`, and gets the renewed one. */
const PAGE_HEADER = 'pups-session'
/** A page session ends after this time without use, and this long after the confirmation (RFC-6 "Deployment modes"). */
const PAGE_IDLE = 15 * 60_000
const PAGE_MAX = 3600_000

/**
 * A page session: signed, not stored. `start` is the time of the confirmation; `v` is derived from the owner's password
 * and passkeys, so that changing them ends every page session.
 */
interface PageSession {
  t: 'page'
  start: number
  v: string
  exp: number
}

async function credentialsVersion(env: Env): Promise<string> {
  const owner = await store(env).owner()
  return (await hashToken([owner?.passwordHash ?? '', ...owner?.passkeys.map(p => p.id) ?? []].join(' '))).slice(0, 16)
}

/** The time of the confirmation that started the request's page session, if it has a valid one. Never in subdomain mode. */
export async function pageSession(req: Request, s: Settings, env: Env): Promise<number | null> {
  const token = req.headers.get(PAGE_HEADER)
  if (s.subdomainMode || !token || token == 'new' || token.length > 1024) return null
  const p = await verify<PageSession>(token, await store(env).secret())
  return p?.t == 'page' && p.start + PAGE_MAX > Date.now() && p.v == await credentialsVersion(env) ? p.start : null
}

/**
 * Adds the renewed page session to an owner page, if the request asked for one (owner.js) and the owner confirmed at
 * `start`, now or when the session began.
 */
export async function withPageSession(req: Request, res: Response, s: Settings, env: Env, start: number | null): Promise<Response> {
  if (s.subdomainMode || start == null || !req.headers.has(PAGE_HEADER)) return res
  const session: PageSession = { t: 'page', start, v: await credentialsVersion(env), exp: Math.min(Date.now() + PAGE_IDLE, start + PAGE_MAX) }
  res.headers.set(PAGE_HEADER, await sign(session, await store(env).secret()))
  return res
}
