import { IDENTITY_KEYS_REL, ISSUER_PROP } from './identity-tokens'

/**
 * Checking the identity tokens of others (Identity Tokens "Checking a token"), for restricted feeds. The keys come from
 * the host-meta.json of the token's domain and the JWK Set it names. Only fetch() and Web Crypto, so that it runs on
 * Workers, Bunny and Node.
 */

/** Seconds of clock skew. */
const SKEW = 60
/** Lifetimes that Identity Tokens allows, in seconds: without a scope, and of a read token. */
const MAX_TTL = 300
const MAX_READ_TTL = 86_400
const MAX_TOKEN = 4096
const MAX_DOC_BYTES = 64 * 1024
const FETCH_TIMEOUT = 5000
const MAX_REDIRECTS = 3
/** How long keys are kept: as their HTTP headers say, but within these limits. */
const MIN_KEEP = 5 * 60_000
const MAX_KEEP = 3600_000
/** How long a domain without usable keys is remembered. */
const FAILURE_KEEP = 60_000
/** After a token with an unknown `kid`, the keys are fetched again at most this often. */
const REFETCH = 5 * 60_000
/** Discoveries started per minute, over all domains: nobody can use the server to flood others with requests. */
const DISCOVERIES = 60
const MAX_CACHED = 1000

interface Rsa { kid: string; n: string; e: string }
/** What a domain announces: its issuer and keys; no issuer if it has none, or they couldn't be fetched. */
interface Known { issuer?: string; keys: Rsa[]; at: number; until: number }

/** The keys of domains, in memory, and the discoveries of the current minute. */
export interface IdentityCache { known: Map<string, Known>; minute: number; started: number }
export const newIdentityCache = (): IdentityCache => ({ known: new Map(), minute: 0, started: 0 })

export interface IdentityChecker {
  /** The origin that tokens must be made for: that of the feed's public URL. */
  audience: string
  cache: IdentityCache
  fetch: typeof fetch
  /** Refuses a URL on a host that isn't public, if fetch() doesn't do that itself: throws. */
  checkUrl?(url: string): Promise<void>
  /** A document that this server serves itself, so that it never fetches from itself. */
  own?(url: string): Promise<string | undefined>
  now?(): number
}

/** A checked token: the domain that acts, and the app. */
export interface Identity { host: string; clientId: string; read: boolean }

/** Too many discoveries: the caller answers 429. */
export class IdentityBusy extends Error {}

const HOST = /^(?=.{4,253}$)(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+(?!\d+$)[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/
const isObject = (v: unknown): v is Record<string, any> => typeof v == 'object' && v != null && !Array.isArray(v)
const isText = (v: unknown): v is string => typeof v == 'string' && !!v

const bytes = (s: string) => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/')), c => c.charCodeAt(0))
const jsonPart = (s: string) => JSON.parse(new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes(s))) as unknown

/** Whether a bearer token is an identity token, a JWT; the servers' own access tokens have no dots. */
export const isIdentityToken = (token: string) => token.split('.').length == 3

/** The body of a response, if it is at most 64 KB. */
async function text(res: Response): Promise<string> {
  const chunks: Uint8Array[] = []
  let size = 0
  const reader = res.body?.getReader()
  for (let r; reader && !(r = await reader.read()).done;) {
    chunks.push(r.value)
    if ((size += r.value.byteLength) > MAX_DOC_BYTES) {
      await reader.cancel()
      throw new Error('larger than 64 KB')
    }
  }
  const all = new Uint8Array(size)
  let at = 0
  for (const c of chunks) all.set(c, at), at += c.byteLength
  return new TextDecoder().decode(all)
}

/** Fetches a JSON document over HTTPS, with at most 3 redirects, and says how long it may be kept (ms). */
async function getJson(c: IdentityChecker, url: string): Promise<{ doc: any; keep: number }> {
  const own = await c.own?.(url)
  if (own != undefined) return { doc: JSON.parse(own), keep: 0 }
  for (let i = 0; i <= MAX_REDIRECTS; i++) {
    if (new URL(url).protocol != 'https:') throw new Error('not an https URL')
    await c.checkUrl?.(url)
    const res = await c.fetch(url, { headers: { accept: 'application/json' }, redirect: 'manual', signal: AbortSignal.timeout(FETCH_TIMEOUT) })
    const location = res.headers.get('location')
    if (res.status >= 300 && res.status < 400 && location) {
      await res.body?.cancel()
      url = new URL(location, url).href
      continue
    }
    if (res.status != 200) throw new Error(`HTTP ${res.status}`)
    const cc = res.headers.get('cache-control') ?? '', age = /no-store|no-cache/i.test(cc) ? undefined : /max-age=(\d{1,9})/i.exec(cc)
    return { doc: JSON.parse(await text(res)), keep: Math.min(MAX_KEEP, Math.max(MIN_KEEP, Number(age?.[1] ?? 0) * 1000)) }
  }
  throw new Error('too many redirects')
}

/** The bits of a base64url number. */
function bits(n: string): number {
  const b = bytes(n), first = b.findIndex(x => !!x)
  return first < 0 ? 0 : (b.length - first) * 8 - Math.clz32(b[first]!) + 24
}

/** Fetches a domain's issuer and keys (Identity Tokens "Announcing the keys"). */
async function discover(c: IdentityChecker, host: string, now: number): Promise<Known> {
  try {
    const meta = await getJson(c, `https://${host}/.well-known/host-meta.json`)
    const link = Array.isArray(meta.doc?.links) ? meta.doc.links.find((l: any) => l?.rel === IDENTITY_KEYS_REL) : undefined
    const issuer = link?.properties?.[ISSUER_PROP]
    if (!isText(issuer) || !isText(link.href) || new URL(link.href).protocol != 'https:') throw new Error('no link to identity keys')
    const set = await getJson(c, link.href)
    const keys = (Array.isArray(set.doc?.keys) ? set.doc.keys as unknown[] : []).filter((k): k is Rsa =>
      isObject(k) && k.kty === 'RSA' && isText(k.kid) && isText(k.n) && isText(k.e) && k.e.length <= 8 && (k.use ?? 'sig') === 'sig' && (k.alg ?? 'RS256') === 'RS256')
      .slice(0, 20).map(({ kid, n, e }) => ({ kid, n, e }))
    return { issuer, keys, at: now, until: now + Math.min(meta.keep, set.keep) }
  } catch {
    return { keys: [], at: now, until: now + FAILURE_KEEP }
  }
}

/** The issuer and keys of a domain, from the cache, or fetched, also if they are old and lack the key `kid`. */
async function keysOf(c: IdentityChecker, host: string, kid: string, now: number): Promise<Known> {
  const { cache } = c
  const known = cache.known.get(host)
  if (known && known.until > now && (!known.issuer || known.keys.some(k => k.kid == kid) || now - known.at < REFETCH)) return known
  const minute = Math.floor(now / 60_000)
  if (cache.minute != minute) Object.assign(cache, { minute, started: 0 })
  // The server's own keys cost no request.
  if (`https://${host}` != c.audience && ++cache.started > DISCOVERIES) throw new IdentityBusy('Too many domains to check; try again in a minute')
  const fresh = await discover(c, host, now)
  cache.known.delete(host)
  if (cache.known.size >= MAX_CACHED) cache.known.delete(cache.known.keys().next().value!)
  cache.known.set(host, fresh)
  return fresh
}

/**
 * Checks an identity token, the cheap checks first, so that a bad token never makes the server fetch anything. Returns
 * undefined for a token that isn't valid. Tokens with the scope `read` are for GET and HEAD of feeds only; the caller
 * sees to that. Throws IdentityBusy.
 */
export async function checkIdentityToken(token: string, c: IdentityChecker): Promise<Identity | undefined> {
  const now = c.now?.() ?? Date.now(), seconds = now / 1000
  const parts = token.split('.')
  if (token.length > MAX_TOKEN || parts.length != 3 || !parts.every(p => /^[\w-]+$/.test(p))) return
  let header, claims, signature
  try {
    header = jsonPart(parts[0]!)
    claims = jsonPart(parts[1]!)
    signature = bytes(parts[2]!)
  } catch {
    return
  }
  if (!isObject(header) || !isObject(claims)) return
  if (!isText(header.typ) || !/^(application\/)?at\+jwt$/i.test(header.typ) || header.alg !== 'RS256' || !isText(header.kid) || 'crit' in header) return
  const { aud, iat, exp, scope, iss, sub, client_id: clientId, jti, nbf } = claims
  if (aud !== c.audience) return
  if (!Number.isFinite(iat) || !Number.isFinite(exp) || exp <= seconds - SKEW || iat > seconds + SKEW || Number.isFinite(nbf) && nbf > seconds + SKEW) return
  if (scope !== undefined && scope !== 'read' || exp - iat > (scope ? MAX_READ_TTL : MAX_TTL)) return
  if (!isText(iss) || !isText(clientId) || !isText(jti) || !isText(sub)) return
  const host = /^https:\/\/([^/]+)\/$/.exec(sub)?.[1]
  // The server's own domain is good as it is, also with a port in a test installation.
  if (!host || !HOST.test(host) && `https://${host}` != c.audience) return

  const known = await keysOf(c, host, header.kid, now)
  const key = known.keys.find(k => k.kid == header.kid)
  if (known.issuer !== iss || !key) return
  try {
    const size = bits(key.n)
    if (size < 2048 || size > 8192) return
    const rsa = { name: 'RSASSA-PKCS1-v1_5', hash: 'SHA-256' }
    const publicKey = await crypto.subtle.importKey('jwk', { kty: 'RSA', n: key.n, e: key.e }, rsa, false, ['verify'])
    if (!await crypto.subtle.verify(rsa.name, publicKey, signature, new TextEncoder().encode(`${parts[0]}.${parts[1]}`))) return
  } catch {
    return
  }
  return { host, clientId, read: scope == 'read' }
}
