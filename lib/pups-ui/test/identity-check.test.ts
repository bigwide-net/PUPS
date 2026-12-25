import { beforeAll, describe, expect, it } from 'vitest'
import { checkIdentityToken, type IdentityChecker, identityLink, IdentityBusy, jwkSet, newIdentityCache, newSigningKey, signIdentityToken, type SigningKey } from '../src'

const AUD = 'https://tim.example.com'
const NOW = Date.parse('2026-12-25T12:00:00Z')
const claims = { iss: 'https://alice.example.com', sub: 'https://alice.example.com/', aud: AUD, client_id: 'https://reader.example/client.json' }
const META = 'https://alice.example.com/.well-known/host-meta.json'
let key: SigningKey, other: SigningKey

beforeAll(async () => {
  [key, other] = await Promise.all([newSigningKey(), newSigningKey()])
})

function setup() {
  const web = new Map<string, { body?: string; status?: number; headers?: Record<string, string> }>([
    [META, { body: JSON.stringify({ links: [identityLink(claims.iss)] }) }],
    [`${claims.iss}/pups/jwks.json`, { body: JSON.stringify(jwkSet([key])) }],
  ])
  const fetched: string[] = []
  const t = { now: NOW }
  const c: IdentityChecker = {
    audience: AUD, cache: newIdentityCache(), now: () => t.now,
    fetch: async input => {
      fetched.push(String(input))
      const w = web.get(String(input))
      return w ? new Response(w.body ?? null, { status: w.status ?? 200, headers: w.headers }) : new Response('', { status: 404 })
    },
  }
  return { web, fetched, c, t }
}

const b64 = (v: unknown) => btoa(JSON.stringify(v)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
/** A token with other claims or header fields, signed with `k`. */
async function custom(c: object, h: object = {}, k = key) {
  const s = Math.floor(NOW / 1000)
  const input = `${b64({ typ: 'at+jwt', alg: 'RS256', kid: k.kid, ...h })}.${b64({ ...claims, iat: s, exp: s + 60, jti: 'x', ...c })}`
  const rsa = { name: 'RSASSA-PKCS1-v1_5', hash: 'SHA-256' }
  const p = await crypto.subtle.importKey('jwk', k.privateJwk, rsa, false, ['sign'])
  const sig = new Uint8Array(await crypto.subtle.sign(rsa.name, p, new TextEncoder().encode(input)))
  return `${input}.${btoa(String.fromCharCode(...sig)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')}`
}

describe('checkIdentityToken', () => {
  it('accepts tokens and read tokens, and keeps the keys', async () => {
    const { c, fetched } = setup()
    expect(await checkIdentityToken(await signIdentityToken(key, claims, false, NOW), c)).toEqual({ host: 'alice.example.com', clientId: claims.client_id, read: false })
    expect(await checkIdentityToken(await signIdentityToken(key, claims, true, NOW), c)).toMatchObject({ read: true })
    expect(fetched).toEqual([META, 'https://alice.example.com/pups/jwks.json'])
  })

  it('rejects bad tokens without fetching anything', async () => {
    const { c, fetched } = setup()
    const s = Math.floor(NOW / 1000)
    const bad = [
      custom({ aud: 'https://bob.example.net' }), custom({ aud: [AUD] }), custom({ exp: s - 61 }), custom({ iat: s + 61, exp: s + 100 }), custom({ exp: s + 301 }),
      custom({ scope: 'read', exp: s + 86_401 }), custom({ scope: 'write' }), custom({ scope: '' }), custom({ exp: undefined }), custom({ iss: undefined }), custom({ jti: '' }),
      custom({ client_id: undefined }), custom({ sub: 'https://alice.example.com' }), custom({ sub: 'https://Alice.example.com/' }), custom({ sub: 'https://alice.example.com:8443/' }),
      custom({ sub: 'https://127.0.0.1/' }), custom({ sub: 'https://a@alice.example.com/' }), custom({ sub: 'https://localhost/' }),
      custom({}, { alg: 'none' }), custom({}, { alg: 'HS256' }), custom({}, { typ: 'JWT' }), custom({}, { kid: undefined }), custom({}, { crit: ['x'] }),
    ]
    for (const [i, t] of bad.entries()) expect(await checkIdentityToken(await t, c), `token ${i}`).toBeUndefined()
    for (const t of ['', 'a.b.c', 'a.b', `${'x'.repeat(5000)}.a.b`]) expect(await checkIdentityToken(t, c)).toBeUndefined()
    expect(fetched).toEqual([])
  })

  it('rejects other signatures, keys and issuers', async () => {
    const { c } = setup()
    const good = await signIdentityToken(key, claims, false, NOW)
    const [h, , sig] = good.split('.')
    expect(await checkIdentityToken(`${h}.${(await custom({ jti: 'y' })).split('.')[1]}.${sig}`, c)).toBeUndefined()
    expect(await checkIdentityToken(await custom({}, { kid: key.kid }, other), c)).toBeUndefined()
    expect(await checkIdentityToken(await custom({}, {}, other), c)).toBeUndefined()
    expect(await checkIdentityToken(await custom({ iss: 'https://evil.example' }), c)).toBeUndefined()
    expect(await checkIdentityToken(good, c)).toBeDefined()
  })

  it('refuses small keys, and domains without a link or with one that is not https', async () => {
    const small = await crypto.subtle.generateKey({ name: 'RSASSA-PKCS1-v1_5', hash: 'SHA-256', modulusLength: 1024, publicExponent: new Uint8Array([1, 0, 1]) }, true, ['sign', 'verify']) as CryptoKeyPair
    const weak = { kid: 'w', createdAt: 0, privateJwk: await crypto.subtle.exportKey('jwk', small.privateKey), publicJwk: await crypto.subtle.exportKey('jwk', small.publicKey) } as SigningKey
    const a = setup()
    a.web.set(`${claims.iss}/pups/jwks.json`, { body: JSON.stringify(jwkSet([weak])) })
    expect(await checkIdentityToken(await custom({}, {}, weak), a.c)).toBeUndefined()
    const good = await signIdentityToken(key, claims, false, NOW)
    for (const links of [undefined, [], [{ ...identityLink(claims.iss), href: 'http://alice.example.com/pups/jwks.json' }], [{ ...identityLink(claims.iss), properties: {} }]]) {
      const { web, c } = setup()
      web.set(META, { body: JSON.stringify({ links }) })
      expect(await checkIdentityToken(good, c)).toBeUndefined()
    }
  })

  it('follows 3 redirects to https URLs, checks every URL, and refuses large documents', async () => {
    const good = await signIdentityToken(key, claims, false, NOW)
    const redirected = (n: number, to = 'https:') => {
      const s = setup(), body = s.web.get(META)!.body
      for (let i = 0; i < n; i++) s.web.set(i ? `https://r${i}.example.com/` : META, { status: 302, headers: { location: `${to}//r${i + 1}.example.com/` } })
      s.web.set(`${to}//r${n}.example.com/`, { body })
      return s
    }
    expect(await checkIdentityToken(good, redirected(3).c)).toBeDefined()
    expect(await checkIdentityToken(good, redirected(4).c)).toBeUndefined()
    expect(await checkIdentityToken(good, redirected(1, 'http:').c)).toBeUndefined()
    const s = redirected(1), checked: string[] = []
    s.c.checkUrl = async url => {
      checked.push(url)
      if (url.includes('r1.')) throw new Error('private')
    }
    expect(await checkIdentityToken(good, s.c)).toBeUndefined()
    expect(checked).toEqual([META, 'https://r1.example.com/'])
    const big = setup()
    big.web.set(META, { body: JSON.stringify({ links: [identityLink(claims.iss)], x: 'x'.repeat(70_000) }) })
    expect(await checkIdentityToken(good, big.c)).toBeUndefined()
  })

  it('fetches a new key after five minutes at the earliest, and all keys after an hour at the latest', async () => {
    const { c, web, fetched, t } = setup()
    web.get(META)!.headers = { 'cache-control': 'max-age=99999' }
    web.get(`${claims.iss}/pups/jwks.json`)!.headers = { 'cache-control': 'max-age=99999' }
    const at = (k: SigningKey) => signIdentityToken(k, claims, false, t.now)
    expect(await checkIdentityToken(await at(key), c)).toBeDefined()
    web.get(`${claims.iss}/pups/jwks.json`)!.body = JSON.stringify(jwkSet([other]))
    expect(await checkIdentityToken(await at(other), c)).toBeUndefined()
    expect(fetched).toHaveLength(2)
    t.now += 301_000
    expect(await checkIdentityToken(await at(other), c)).toBeDefined()
    expect(await checkIdentityToken(await at(key), c)).toBeUndefined()
    expect(fetched).toHaveLength(4)
    t.now += 3601_000
    expect(await checkIdentityToken(await at(other), c)).toBeDefined()
    expect(fetched).toHaveLength(6)
  })

  it('limits the discoveries, and remembers failures for a minute', async () => {
    const { c, fetched, t } = setup()
    const at = (host: string) => signIdentityToken(key, { ...claims, sub: `https://${host}/` }, false, t.now)
    for (let i = 0; i < 60; i++) expect(await checkIdentityToken(await at('x.example.com'), c)).toBeUndefined()
    expect(fetched).toHaveLength(1)
    for (let i = 0; i < 59; i++) await checkIdentityToken(await at(`h${i}.example.com`), c)
    await expect(checkIdentityToken(await at('one-more.example.com'), c)).rejects.toThrow(IdentityBusy)
    t.now += 61_000
    expect(await checkIdentityToken(await signIdentityToken(key, claims, false, t.now), c)).toBeDefined()
  })

  it('reads the documents of its own server without a request', async () => {
    const { c, web, fetched } = setup()
    const docs = new Map([...web].map(([k, v]) => [k, v.body]))
    c.own = async url => docs.get(url)
    expect(await checkIdentityToken(await signIdentityToken(key, claims, false, NOW), c)).toBeDefined()
    expect(fetched).toEqual([])
  })
})
