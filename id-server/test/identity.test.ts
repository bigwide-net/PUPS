import { beforeAll, describe, expect, it } from 'vitest'
import { api, call, mockFetch, register, sql, useVars } from './helpers'

// Identity tokens: the link in host-meta.json, the JWK Set, the tokens from the API and their log.

const HOST = 'voter.downread.test'
const ORIGIN = `https://${HOST}`
const KEYS_REL = 'https://bigwide.net/ns/identity-keys'
const ISSUER_PROP = 'https://bigwide.net/ns/issuer'
const POLLS = 'https://polls.example.com'

const b64 = (s: string) => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/') + '==='.slice((s.length + 3) % 4)), c => c.charCodeAt(0))
const part = (token: string, i: number) => JSON.parse(new TextDecoder().decode(b64(token.split('.')[i]!)))
const hostMeta = async (host = HOST) => await (await call(`https://${host}/.well-known/host-meta.json`)).json() as any
const keysLink = async (host = HOST) => (await hostMeta(host)).links.find((l: any) => l.rel == KEYS_REL)
const token = (body: unknown, userId = 'v-1') => api('POST', `/users/${userId}/identity-tokens`, body)

/** Checks a token as another site does: the key from the link in the id's host-meta.json, the issuer from its property. */
async function verifies(t: string, host = HOST) {
  const link = await keysLink(host)
  const { keys } = await (await call(link.href)).json() as any
  const jwk = keys.find((k: any) => k.kid == part(t, 0).kid)
  if (!jwk || part(t, 1).iss != link.properties[ISSUER_PROP]) return false
  const key = await crypto.subtle.importKey('jwk', jwk, { name: 'RSASSA-PKCS1-v1_5', hash: 'SHA-256' }, false, ['verify'])
  const [h, p, sig] = t.split('.')
  return crypto.subtle.verify('RSASSA-PKCS1-v1_5', key, b64(sig!), new TextEncoder().encode(`${h}.${p}`))
}

beforeAll(async () => {
  mockFetch()
  await register('v-1', 'voter', 'Vera Voter')
})

describe('identity tokens', () => {
  it('are announced in host-meta.json, with a key set that is empty before the first token', async () => {
    expect(await keysLink()).toEqual({ rel: KEYS_REL, type: 'application/jwk-set+json', href: `${ORIGIN}/pups/jwks.json`, properties: { [ISSUER_PROP]: ORIGIN } })
    // An id is no PUPS server: nothing else is announced.
    expect((await hostMeta()).links.map((l: any) => l.rel)).toEqual(['https://bigwide.net/ns/mention', KEYS_REL])
    const r = await call(`${ORIGIN}/pups/jwks.json`)
    expect([r.status, r.headers.get('access-control-allow-origin'), r.headers.get('cache-control')]).toEqual([200, '*', 'public, max-age=600'])
    expect(await r.json()).toEqual({ keys: [] })
    const pre = await call(`${ORIGIN}/pups/jwks.json`, { method: 'OPTIONS' })
    expect([pre.status, pre.headers.get('access-control-allow-methods')]).toEqual([204, 'GET, HEAD, OPTIONS'])
    expect((await call(`${ORIGIN}/pups/jwks.json`, { method: 'PUT', body: '{}' })).status).toBe(405)
    expect((await api('GET', '/users/v-1/identity-tokens')).body).toEqual({ uses: [] })
  })

  it('are signed for one audience, and check out with the key that host-meta.json leads to', async () => {
    const before = Math.floor(Date.now() / 1000)
    const { status, body, res } = await token({ audience: POLLS })
    expect([status, res.headers.get('cache-control')]).toEqual([200, 'no-store'])
    expect(body).toEqual({ token: expect.any(String), audience: POLLS, read: false, expiresAt: expect.stringMatching(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/) })
    const header = part(body.token, 0), claims = part(body.token, 1)
    expect(header).toEqual({ typ: 'at+jwt', alg: 'RS256', kid: expect.any(String) })
    expect(claims).toEqual({
      iss: ORIGIN, sub: `${ORIGIN}/`, aud: POLLS, client_id: 'https://downread.test/', iat: expect.any(Number), exp: claims.iat + 60,
      jti: expect.stringMatching(/^[\w-]{22}$/),
    })
    expect(claims.iat).toBeGreaterThanOrEqual(before)
    expect(Date.parse(body.expiresAt)).toBe(claims.exp * 1000)
    expect(await verifies(body.token)).toBe(true)
    const { keys } = await (await call(`${ORIGIN}/pups/jwks.json`)).json() as any
    expect(keys).toEqual([{ kty: 'RSA', use: 'sig', alg: 'RS256', kid: header.kid, n: expect.any(String), e: 'AQAB' }])
    expect(b64(keys[0].n).length).toBe(256)

    // The same key signs the next one; a forged token doesn't check out.
    const next = (await token({ audience: 'https://groups.example.com:8443' })).body.token
    expect([part(next, 0).kid, part(next, 1).aud, await verifies(next)]).toEqual([header.kid, 'https://groups.example.com:8443', true])
    const [h, , sig] = next.split('.')
    const forged = `${h}.${btoa(JSON.stringify({ ...part(next, 1), sub: 'https://someone.downread.test/' })).replace(/=+$/, '')}.${sig}`
    expect(await verifies(forged)).toBe(false)
  })

  it('are read tokens with read, good for a day', async () => {
    const { body } = await token({ audience: 'https://comments.example.org', read: true })
    const claims = part(body.token, 1)
    expect([body.read, claims.scope, claims.exp - claims.iat, await verifies(body.token)]).toEqual([true, 'read', 86400, true])
    expect(part((await token({ audience: POLLS, read: false })).body.token, 1).scope).toBeUndefined()
  })

  it('carry the configured client_id', async () => {
    useVars({ IDENTITY_CLIENT_ID: 'https://app.downread.test/oauth/client.json' })
    expect(part((await token({ audience: POLLS })).body.token, 1).client_id).toBe('https://app.downread.test/oauth/client.json')
    useVars()
  })

  it('are refused for anything but one https origin, and for users without an id', async () => {
    for (const audience of ['https://polls.example.com/', 'https://polls.example.com/vote', 'http://polls.example.com', 'https://127.0.0.1', 'https://localhost',
      'https://Polls.example.com', 'https://u@polls.example.com', 'polls.example.com', ''])
      expect((await token({ audience })).body, audience).toMatchObject({ error: 'invalid_audience' })
    for (const body of [{}, { audience: [POLLS] }, { audience: POLLS, read: 'yes' }])
      expect([(await token(body)).status, (await token(body)).body.error]).toEqual([400, 'invalid_request'])
    expect((await token({ audience: POLLS }, 'nobody')).status).toBe(404)
    expect((await api('GET', '/users/nobody/identity-tokens')).status).toBe(404)
    expect((await api('DELETE', '/users/v-1/identity-tokens')).status).toBe(405)
    expect((await api('POST', '/users/v-1/identity-tokens', { audience: POLLS }, 'wrong-token')).status).toBe(401)
    // The id's host hands out nothing.
    expect((await call(`${ORIGIN}/api/v1/users/v-1/identity-tokens`, { method: 'POST', body: '{}' })).status).toBe(404)
  })

  it('are logged per audience for 30 days, and limited per minute', async () => {
    const { uses } = (await api('GET', '/users/v-1/identity-tokens')).body
    expect(uses.map((u: any) => [u.audience, u.count, u.reads])).toEqual([
      [POLLS, 3, 0], ['https://comments.example.org', 1, 1], ['https://groups.example.com:8443', 1, 0],
    ])
    expect(uses[0].last).toMatch(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/)
    // The key is nowhere but in the id's storage, and no part of the log or the API.
    expect((await sql(HOST, "SELECT value FROM kv WHERE key = 'identity-key'"))[0]!.value).toContain('"privateJwk"')

    await sql(HOST, 'UPDATE identity_log SET at = ? WHERE audience = ?', Date.now() - 31 * 86400_000, 'https://comments.example.org')
    expect((await api('GET', '/users/v-1/identity-tokens')).body.uses.map((u: any) => u.audience)).toEqual([POLLS, 'https://groups.example.com:8443'])
    expect((await token({ audience: POLLS })).status).toBe(200)
    expect((await sql(HOST, 'SELECT COUNT(*) AS n FROM identity_log WHERE audience = ?', 'https://comments.example.org'))[0]!.n).toBe(0)

    useVars({ IDENTITY_TOKENS_PER_MINUTE: '6' })
    expect((await token({ audience: POLLS })).status).toBe(200)
    const limited = await token({ audience: POLLS })
    expect([limited.status, limited.body.error, limited.res.headers.get('retry-after')]).toEqual([429, 'too_many_tokens', '60'])
    useVars()
    expect((await token({ audience: POLLS })).status).toBe(200)
  })

  it('end with the name: a renamed id has a new key and an empty log, and its old tokens check out nowhere', async () => {
    await register('v-2', 'mover', 'Mo Mover')
    const old = (await token({ audience: POLLS, read: true }, 'v-2')).body.token
    expect(await verifies(old, 'mover.downread.test')).toBe(true)
    expect((await api('POST', '/users/v-2/rename', { name: 'moved' })).status).toBe(200)
    expect(await (await call('https://mover.downread.test/.well-known/host-meta.json')).json())
      .toEqual({ properties: { 'https://bigwide.net/ns/redirect-profile': 'https://moved.downread.test/' } })
    expect((await call('https://mover.downread.test/pups/jwks.json')).status).toBe(404)
    // With no post online, only the redirect is left of the old id, no key and no log.
    expect(await sql('mover.downread.test', 'SELECT key FROM kv')).toEqual([{ key: 'profile' }])
    expect(await sql('mover.downread.test', 'SELECT * FROM identity_log')).toEqual([])

    expect((await api('GET', '/users/v-2/identity-tokens')).body).toEqual({ uses: [] })
    const fresh = (await token({ audience: POLLS }, 'v-2')).body.token
    expect([part(fresh, 1).sub, part(fresh, 0).kid == part(old, 0).kid, await verifies(fresh, 'moved.downread.test')])
      .toEqual(['https://moved.downread.test/', false, true])
    expect(await verifies(old, 'moved.downread.test')).toBe(false)

    expect((await api('DELETE', '/users/v-2')).status).toBe(204)
    expect((await call('https://moved.downread.test/pups/jwks.json')).status).toBe(404)
    expect((await token({ audience: POLLS }, 'v-2')).status).toBe(404)
  })
})
