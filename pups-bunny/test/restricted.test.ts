import { beforeAll, describe, expect, it, vi } from 'vitest'
import { identityLink, jwkSet, newSigningKey, signIdentityToken, type SigningKey } from 'pups-ui'
import { signingKey } from '../src/oauth'
import { store } from '../src/settings'
import { storage, web } from './fakes'
import { bearer, call, connect, env, form, mockClientFetch, ORIGIN, PASSWORD, put, registerClient, settle, setupOwner, testEnv, useEnv } from './helpers'

/** Restricted feeds: who reads the feed file, its archives and its comment feeds, and what host-meta.json says. */
const app = registerClient('feed-app.example')
const FEED_REL = 'https://bigwide.net/ns/feed'
const ACCESS = 'https://bigwide.net/ns/access'
const COMMENTS = `${ORIGIN}/pups/comments`
const FEED = `${ORIGIN}/feed/family.json`
let token: string, identify: string
const keys: Record<string, SigningKey> = {}

/** An identity token of `host` for this server. */
const as = (host: string, extra: object = {}, read = true) =>
  signIdentityToken(keys[host]!, { iss: `https://${host}`, sub: `https://${host}/`, aud: ORIGIN, client_id: 'https://reader.example/client.json', ...extra }, read)
const feedBody = (domains?: string[], extra: Record<string, unknown> = {}) => ({
  version: 'https://jsonfeed.org/version/1.1', title: 'Family', items: [], _pups: { pupsControlled: true },
  ...domains && { _access: { level: 'restricted', domains } }, ...extra,
})
const post = (item: unknown) =>
  call('/files/feed/family.json', { method: 'POST', body: JSON.stringify(item), headers: bearer(token, { 'content-type': 'application/json' }) })
const get = (path: string, t?: string, init: RequestInit = {}) => call(path, { ...init, headers: t ? bearer(t) : {} })
const feed = async (path = '/files/feed/family.json') => await (await get(path, token)).json() as any
const putFeed = (doc: unknown, path = '/feed/family.json') => put(path, token, JSON.stringify(doc))
const hostMeta = (body: object) =>
  call('/pups/host-meta', { method: 'POST', headers: bearer(token, { 'content-type': 'application/json' }), body: JSON.stringify(body) })
const link = async () => (await (await call('/.well-known/host-meta.json')).json() as any).links.find((l: any) => l.href == FEED)

beforeAll(async () => {
  mockClientFetch()
  await setupOwner()
  token = (await connect(app, 'write:/feed.json write:/feed/')).access_token
  identify = (await connect(registerClient('login.example'), 'identify')).access_token
  for (const host of ['alice.example.com', 'bob.example.net', 'carol.example.org']) {
    keys[host] = await newSigningKey()
    web.set(`https://${host}/.well-known/host-meta.json`, { body: JSON.stringify({ links: [identityLink(`https://${host}`)] }) })
    web.set(`https://${host}/pups/jwks.json`, { body: JSON.stringify(jwkSet([keys[host]!])) })
  }
  keys['tim.example.com'] = await signingKey(env)
  expect((await putFeed(feedBody(['alice.example.com', 'bob.example.net'], {
    items: [{ id: 'first', content_text: 'Hello family' }], _submissions: { url: COMMENTS, republish: 'full', policies: { comments: { requireSocialSpec: true } } },
  }))).status).toBe(201)
})

describe('restricted feeds', () => {
  it('are announced in the configuration document', async () => {
    expect((await (await call('/personal-storage.json')).json() as any).restricted_feeds).toBe(true)
  })

  it('are read by the owner, the members and the apps that write them, at every URL', async () => {
    const [alice, carol, owner, forged] = await Promise.all([as('alice.example.com'), as('carol.example.org'), as('tim.example.com'),
      signIdentityToken(keys['carol.example.org']!, { iss: 'https://alice.example.com', sub: 'https://alice.example.com/', aud: ORIGIN, client_id: 'x' }, true)])
    for (const path of ['/feed/family.json', '/files/feed/family.json', '/feed/family/feed.000000.json', '/files/feed/family/feed.000000.json'])
      for (const method of ['GET', 'HEAD']) {
        const none = await get(path, undefined, { method })
        expect([none.status, none.headers.get('www-authenticate'), none.headers.get('cache-control'), none.headers.get('vary'), none.headers.get('access-control-allow-origin')], path)
          .toEqual([401, 'Bearer identity="required"', 'no-store', 'Authorization', '*'])
        expect(none.headers.get('access-control-expose-headers')).toContain('WWW-Authenticate')
        for (const t of [alice, owner, token, await as('alice.example.com', {}, false)]) {
          const ok = await get(path, t, { method })
          expect([ok.status, ok.headers.get('cache-control'), ok.headers.get('vary')], path).toEqual([200, 'private, no-store', 'Authorization'])
        }
        const other = await get(path, carol, { method })
        expect([other.status, other.headers.get('www-authenticate'), other.headers.get('cache-control')]).toEqual([403, null, 'no-store'])
        expect((await get(path, identify, { method })).headers.get('www-authenticate')).toBe('Bearer error="insufficient_scope"')
        for (const t of [forged, 'nonsense', 'a.b.c', await as('alice.example.com', { aud: 'https://bob.example.net' })]) {
          const bad = await get(path, t, { method })
          expect([bad.status, bad.headers.get('www-authenticate')]).toEqual([401, 'Bearer error="invalid_token"'])
        }
      }
    // Members see each other; archives don't have the list.
    expect((await (await get('/feed/family.json', alice)).json() as any)._access.domains).toEqual(['alice.example.com', 'bob.example.net'])
    expect((await (await get('/feed/family/feed.000000.json', alice)).json() as any)._access).toEqual({ level: 'restricted' })
  })

  it('never tell whether a file exists, and leave media alone', async () => {
    for (const path of ['/feed/family/feed.000009.json', '/feed/family/comments/9.json'])
      expect([(await get(path)).status, (await get(path, await as('carol.example.org'))).status, (await get(path, await as('alice.example.com'))).status]).toEqual([401, 403, 404])
    expect((await put('/feed/family/media/x9.json', token, '{}')).status).toBe(201)
    expect((await get('/feed/family/media/x9.json')).status).toBe(200)
  })

  it('stay restricted unless an app says otherwise', async () => {
    const codes = async (doc: unknown) => {
      const r = await putFeed(doc)
      return [r.status, r.status < 300 ? '' : (await r.json() as any).error]
    }
    const { _access, ...rest } = await feed()
    expect(await codes(rest)).toEqual([409, 'access_missing'])
    expect(await codes({ version: rest.version, title: 'Mine', items: [] })).toEqual([409, 'access_missing'])
    expect(await codes({ ...rest, _access: { level: 'restricted', domains: ['Not a domain'] } })).toEqual([400, 'invalid_access'])
    const plain = await put('/feed/plain.json', token, JSON.stringify({ version: rest.version, title: 'Plain', items: [], _access }))
    expect([plain.status, (await plain.json() as any).error]).toEqual([400, 'invalid_access'])
    expect((await feed())._access.domains).toEqual(['alice.example.com', 'bob.example.net'])
  })

  it('stop being readable for a removed member at once', async () => {
    const bob = await as('bob.example.net')
    expect((await get('/feed/family.json', bob)).status).toBe(200)
    const doc = await feed()
    expect((await putFeed({ ...doc, _access: { ...doc._access, domains: ['alice.example.com'] } })).status).toBe(200)
    expect([(await get('/feed/family.json', bob)).status, (await get('/feed/family/feed.000000.json', bob)).status]).toEqual([403, 403])
  })

  it('are marked in host-meta.json by the server alone', async () => {
    const add = { action: 'add', rel: FEED_REL, href: FEED, titles: { default: 'Family' } }
    expect((await hostMeta({ ...add, properties: { [ACCESS]: 'personal' } })).status).toBe(403)
    expect((await hostMeta(add)).status).toBe(201)
    expect((await link()).properties[ACCESS]).toBe('restricted')
    expect((await hostMeta({ ...add, titles: { default: 'Our family' } })).status).toBe(201)
    expect([(await link()).titles.default, (await link()).properties[ACCESS]]).toEqual(['Our family', 'restricted'])
    const doc = await feed()
    expect((await putFeed({ ...doc, _access: { level: 'public' } })).status).toBe(200)
    expect([(await get('/feed/family.json')).status, (await get('/feed/family/feed.000000.json')).status, ACCESS in (await link()).properties]).toEqual([200, 200, false])
    expect((await putFeed({ ...await feed(), _access: doc._access })).status).toBe(200)
    expect([(await get('/feed/family/feed.000000.json')).status, (await link()).properties[ACCESS]]).toEqual([401, 'restricted'])
  })

  it('are listed with their members on the feeds page', async () => {
    const html = await (await call('/pups/feed-settings', { method: 'POST', body: form({ password: PASSWORD, show: '1' }) })).text()
    expect(html).toContain(`<code>${FEED}</code></a></td><td>Only you and:<ul><li><a href="https://alice.example.com/">alice.example.com</a></li></ul></td>`)
  })

  it('are no topic of the WebSub hub', async () => {
    await put('/feed/news.json', token, JSON.stringify(feedBody(undefined, { title: 'News' })))
    await putFeed({ ...await feed(), title: 'The family' })
    expect([(await feed()).hubs, (await feed('/files/feed/news.json')).hubs?.length]).toEqual([undefined, 1])
    expect([(await get('/feed/family.json', token)).headers.get('link'), !!(await get('/feed/news.json')).headers.get('link')]).toEqual([null, true])
    const subscribe = (topic: string) => call('/pups/websub', { method: 'POST', body: new URLSearchParams({ 'hub.mode': 'subscribe', 'hub.topic': topic, 'hub.callback': 'https://reader.example/cb' }) })
    expect([(await subscribe(FEED)).status, (await subscribe(`${ORIGIN}/feed/news.json`)).status]).toEqual([400, 202])
    await settle()
  })

  it('take comments from members only, and protect them too', async () => {
    const comment = async (host: string) => {
      const source = `https://${host}/feed.json`
      web.set(source, {
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ version: 'https://jsonfeed.org/version/1.1', title: 'Mine', items: [{
          id: 'c1', url: `https://${host}/c1`, content_html: '<p>Lovely!</p>', _source: { accounts: { socialspec: `@${host}` }, inReplyTo: `${FEED}#first` } }] }),
      })
      const res = await call('/pups/comments', { method: 'POST', body: new URLSearchParams({ source: `${source}#c1`, target: `${FEED}#first` }) })
      expect(res.status, await res.clone().text()).toBe(201)
      await settle()
      return await (await call(res.headers.get('location')!, { headers: { accept: 'application/json' } })).json() as any
    }
    expect(await comment('carol.example.org')).toMatchObject({ status: 'failure', code: 'restricted' })
    // A member's comment needs no approval (Restricted Feeds `autoApprove`).
    expect((await comment('alice.example.com')).status).toBe('success')
    // The owner's own comment is published at once.
    expect((await post({ id: 'mine', content_html: '<p>Thanks!</p>', _source: { accounts: { socialspec: '@tim.example.com' }, inReplyTo: `${FEED}#first` } })).status).toBe(201)
    await call('/pups/comments', { method: 'POST', body: new URLSearchParams({ source: `${FEED}#mine`, target: `${FEED}#first` }) })
    await settle()
    const comments = '/feed/family/comments/0.json'
    expect([(await get(comments)).status, (await get(comments, await as('carol.example.org'))).status]).toEqual([401, 403])
    const doc = await (await get(comments, await as('alice.example.com'))).json() as any
    expect([doc.items.length, doc._access]).toEqual([2, { level: 'restricted' }])
  })

  it('take encrypted comments, and say so, whatever an app writes (Encrypted Submissions)', async () => {
    const doc = await feed()
    expect(doc._submissions.encryption).toEqual(['A256GCM'])
    const { encryption: _, ...submissions } = doc._submissions
    expect((await putFeed({ ...doc, _submissions: { ...submissions, encryption: ['ROT13'] } })).status).toBe(200)
    expect((await feed())._submissions.encryption).toEqual(['A256GCM'])

    const b64 = (b: ArrayBuffer | Uint8Array) => btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
    const raw = crypto.getRandomValues(new Uint8Array(32)), iv = crypto.getRandomValues(new Uint8Array(12))
    const prot = b64(new TextEncoder().encode(JSON.stringify({ alg: 'dir', enc: 'A256GCM', cty: 'application/feed+json' })))
    const sealed = new Uint8Array(await crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData: new TextEncoder().encode(prot) },
      await crypto.subtle.importKey('raw', raw, 'AES-GCM', false, ['encrypt']), new TextEncoder().encode(JSON.stringify({
        version: 'https://jsonfeed.org/version/1.1', title: 'Mine', items: [
          { id: 'c2', content_html: '<p>Our secret</p>', _source: { accounts: { socialspec: '@alice.example.com' }, inReplyTo: `${FEED}#first` } }],
      }))))
    const source = 'https://alice.example.com/enc/x.json'
    web.set(source, { headers: { 'content-type': 'application/json' }, body: JSON.stringify({ protected: prot, iv: b64(iv), ciphertext: b64(sealed.slice(0, -16)), tag: b64(sealed.slice(-16)) }) })
    const send = async (key: string) => {
      const res = await call('/pups/comments', { method: 'POST', body: new URLSearchParams({ source: `${source}#c2`, target: `${FEED}#first`, source_key: key }) })
      expect(res.status, await res.clone().text()).toBe(201)
      await settle()
      return await (await call(res.headers.get('location')!)).json() as any
    }
    const log = vi.spyOn(console, 'log')
    expect((await send(b64(raw))).status).toBe('success')
    expect(await send(b64(iv).padEnd(43, 'A'))).toMatchObject({ status: 'failure', code: 'decryption-failed' })
    expect(JSON.stringify(log.mock.calls)).toContain('comment.member')
    expect(JSON.stringify(log.mock.calls)).not.toContain(b64(raw))
    log.mockRestore()
    const comments = await (await get('/feed/family/comments/0.json', token)).json() as any
    expect(comments.items.map((i: any) => i.content_html)).toContain('<p>Our secret</p>')
    expect(JSON.stringify(comments)).not.toContain(source)
  })

  it('from before the update say once that comments may be encrypted', async () => {
    const read = async (p: string) => JSON.parse(new TextDecoder().decode(storage.get(p.slice(1))!.bytes))
    const names = ['/feed/family.json', '/feed/old1.json', '/feed/old2.json', '/feed/old3.json']
    for (const p of names.slice(1))
      expect((await putFeed({ ...feedBody(), _submissions: { url: COMMENTS, republish: 'full', policies: { comments: {} } } }, p)).status).toBe(201)
    await settle()
    for (const p of names) {
      const { _submissions: { encryption: _, ...submissions }, ...doc } = await read(p)
      await env.files!.put(p.slice(1), new TextEncoder().encode(JSON.stringify({ ...doc, _submissions: submissions })))
    }
    await store(env).setSetting('encryption', undefined)
    useEnv(testEnv())
    // As many requests as it takes.
    for (let i = 0; i < 5; i++) {
      await call('/personal-storage.json')
      await settle()
    }
    expect(await Promise.all(names.map(async p => (await read(p))._submissions.encryption))).toEqual(Array(4).fill(['A256GCM']))
    useEnv(undefined)
    for (const p of names.slice(1)) await call(`/files${p}`, { method: 'DELETE', headers: bearer(token) })
  })

  it('take their archives and comment feeds along when deleted', async () => {
    const names = async () => [...storage.keys()].filter((k: string) => /family(\/(feed\.|comments)|\.json|\/\d)/.test(k)).sort()
    expect(await names()).toEqual(['feed/family.json', 'feed/family/comments/0.json', 'feed/family/feed.000000.json'])
    expect((await call('/files/feed/family.json', { method: 'DELETE', headers: bearer(token) })).status).toBe(204)
    expect(await names()).toEqual([])
    expect([(await get('/feed/family.json')).status, (await get('/feed/family/media/x9.json')).status]).toEqual([404, 200])
  })
})

describe('the archives and comment feeds of restricted feeds', () => {
  const path = '/feed/club.json', restricted = { level: 'restricted', domains: ['alice.example.com'] }
  const read = async (path: string) => JSON.parse(new TextDecoder().decode(storage.get(path.slice(1))!.bytes))
  const drop = async (path: string) => void storage.delete(path.slice(1))
  const store = async (path: string, text: string) => void await env.files!.put(path.slice(1), new TextEncoder().encode(text))
  const change = async (_access: object) => (await putFeed({ ...await feed(`/files${path}`), _access }, path)).status
  // More than bunny marks per request.
  const parts = ['/feed/club/feed.000000.json', '/feed/club/feed.000001.json', ...Array.from({ length: 12 }, (_, i) => `/feed/club/comments/${i}.json`), ...Array.from({ length: 10 }, (_, i) => `/feed/club/comments/${i}/c1.json`)]
  const marks = async () => (await Promise.all(parts.map(read))).filter(d => JSON.stringify(d._access) == '{"level":"restricted"}').length

  it('are marked and opened with the feed, if need be over several writes', async () => {
    const items = Array.from({ length: 25 }, (_, i) => ({ id: `i${i}`, content_text: 'Hi' }))
    expect((await putFeed(feedBody(undefined, { items }), path)).status).toBe(201)
    for (const p of parts.slice(2)) await store(p, JSON.stringify({ version: 'https://jsonfeed.org/version/1.1', title: 'Comments', items: [] }))
    expect(await marks()).toBe(0)
    // As many writes as it takes: each marks 6 files at most.
    const settled = async (access: object) => {
      let writes = 0, last = -1
      for (let now = await marks(); now != last || writes < 5; writes++) {
        last = now
        expect(await change(access)).toBe(200)
        now = await marks()
      }
      return last
    }
    expect(await change(restricted)).toBe(200)
    expect(await marks()).toBeLessThan(parts.length)
    expect(await settled(restricted)).toBe(parts.length)
    expect(await settled({ level: 'public' })).toBe(0)
    // Opened before all of them were marked.
    expect(await change(restricted)).toBe(200)
    expect(await settled({ level: 'public' })).toBe(0)
    expect(await settled(restricted)).toBe(parts.length)
    expect([...storage.keys()].filter(k => k.includes('access-sync'))).toEqual([])
  })

  it('stay closed without the feed file', async () => {
    const doc = await read(path), { _access, ...open } = doc, { _pups, ...plain } = open
    const [alice, owner] = await Promise.all([as('alice.example.com'), as('tim.example.com')])
    for (const broken of [undefined, '{"items": [', '[]']) {
      await (broken ? store(path, broken) : drop(path))
      for (const p of [parts[0]!, parts[2]!, parts.at(-1)!])
        expect(await Promise.all([undefined, alice, owner, token].map(async t => (await get(p, t)).status)), `${p} ${broken}`).toEqual([401, 403, 200, 200])
      for (const d of [open, plain]) {
        const r = await putFeed(d, path)
        expect([r.status, (await r.json() as any).error]).toEqual([409, 'access_missing'])
      }
    }
    await drop(path)
    expect((await putFeed({ ...doc, items: [], _access: { level: 'public' } }, path)).status).toBe(201)
    expect((await get(parts[0]!)).status).toBe(200)
  })

  it('are refused if the server did not make them', async () => {
    const old = `${ORIGIN}/feed/old/2024.json`
    await put('/feed/old/2024.json', token, JSON.stringify({ version: 'https://jsonfeed.org/version/1.1', title: 'Old', items: [] }))
    const res = await putFeed(feedBody([], { next_url: old }), '/feed/new.json')
    expect([res.status, await res.json()]).toEqual([409, expect.objectContaining({ error: 'access_unsupported' })])
    expect((await get('/feed/new.json')).status).toBe(404)
    await call('/files/feed/old/2024.json', { method: 'DELETE', headers: bearer(token) })
    expect((await putFeed(feedBody([], { next_url: old }), '/feed/new.json')).status).toBe(201)
    expect((await putFeed(feedBody([], { next_url: 'https://elsewhere.example/2024.json' }), '/feed/other.json')).status).toBe(201)
  })

  it('are deleted with the feed, over several requests if need be', async () => {
    expect(await change({ level: 'restricted', domains: [] })).toBe(200)
    for (const p of parts.slice(2)) await store(p, '{}')
    const remove = async () => (await call(`/files${path}`, { method: 'DELETE', headers: bearer(token) })).status
    const statuses = [await remove()]
    while (statuses.at(-1) == 503 && statuses.length < 9) statuses.push(await remove())
    expect([statuses[0], statuses.at(-1), [...storage.keys()].filter(k => k.startsWith('feed/club'))]).toEqual([503, 204, []])
  })
})
