import { env } from 'cloudflare:workers'
import { runInDurableObject } from 'cloudflare:test'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { HOST_META_KEY } from '../src/hostmeta'
import {
  authorizeUrl, call, cimdFetches, connect, form, jsonFeed, mockClientFetch, ORIGIN, PASSWORD, pkce, put, registerClient, settle, setupOwner, useEnv, web,
} from './helpers'

/** The built-in receiver (pups-inbox) and the homepage (webpup) on Cloudflare. pups-inbox has the detailed tests. */
const MENTION = `${ORIGIN}/pups/mention`
const COMMENTS = `${ORIGIN}/pups/comments`
const INBOX_KEY = 'pups/private/inbox.json'

const send = (endpoint: string, source: string, target: string) =>
  call(endpoint, { method: 'POST', body: form({ source, target }), headers: { origin: 'https://bob.example' } })
const inbox = async () => {
  const obj = await env.FILES.get(INBOX_KEY)
  return obj ? await obj.json() as any : undefined
}
const stub = (): any => env.STORE.get(env.STORE.idFromName('owner'))
const homepage = (fields: Record<string, string>) => call('/pups/homepage', { method: 'POST', body: form({ password: PASSWORD, ...fields }) })

beforeAll(async () => {
  mockClientFetch()
  await setupOwner()
})

describe('the receiver', () => {
  it('is declared in the configuration document, host-meta.json and the well-known paths', async () => {
    const c = await (await call('/personal-storage.json')).json() as any
    expect([c.mention_endpoint, c.comment_endpoint]).toEqual([MENTION, COMMENTS])
    expect(c.well_known_paths).toContainEqual({ path: '/pups/private/inbox.json' })
    const hm = await (await call('/.well-known/host-meta.json')).json() as any
    expect(hm.links).toContainEqual({ rel: 'https://bigwide.net/ns/mention', href: MENTION })
  })

  it('adds the mention link to a stored host-meta.json once, and never again after the owner removed it', async () => {
    const doc = { links: [{ rel: 'https://bigwide.net/ns/personal-storage', type: 'application/json', href: `${ORIGIN}/personal-storage.json` }] }
    await env.FILES.put(HOST_META_KEY, JSON.stringify(doc))
    await (runInDurableObject as any)(stub(), (o: any) => o.setSetting('mention-link', undefined))
    useEnv({ ...env })
    const links = async () => (await (await call('/.well-known/host-meta.json')).json() as any).links.map((l: any) => l.rel)
    expect(await links()).toEqual(['https://bigwide.net/ns/personal-storage', 'https://bigwide.net/ns/mention'])
    await env.FILES.put(HOST_META_KEY, JSON.stringify(doc))
    useEnv({ ...env })
    expect(await links()).toEqual(['https://bigwide.net/ns/personal-storage'])
    useEnv(undefined)
    await env.FILES.delete(HOST_META_KEY)
  })

  it('puts mentions into the inbox after the response, and dismisses them', async () => {
    const src = 'https://bob.example/feed.json'
    web.set(src, { headers: { 'content-type': 'application/feed+json' }, body: jsonFeed([{ id: 'p-1', title: 'Hi', content_text: 'Thanks, @tim.example.com!' }]) })
    const res = await send(MENTION, `${src}#p-1`, `${ORIGIN}/`)
    expect([res.status, res.headers.get('access-control-allow-origin')]).toEqual([202, '*'])
    await settle()
    expect(cimdFetches).toContain(src)
    const feed = await inbox()
    expect(feed._inbox.writer).toBe('pups')
    const item = feed.items[0]
    expect([item.title, item._inbox.type, item._inbox.source]).toEqual(['Hi', 'mention', `${src}#p-1`])

    const apps = await (await call('/pups/apps', { method: 'POST', body: form({ password: PASSWORD }) })).text()
    expect(apps).toContain('<h2 id="inbox-heading">Inbox</h2>')

    const link = /href="([^"]+)">Dismiss</.exec(item.content_html)![1]!.replace(/&amp;/g, '&')
    const page = await call(link)
    expect([page.status, page.headers.get('access-control-allow-origin')]).toEqual([200, null])
    expect(await page.text()).toContain('Dismiss this mention?')
    const action = feed._actions.templates.dismiss.action.replace('{id}', encodeURIComponent(item.id))
    expect((await call(action.replace(/key=[\w-]+/, 'key=wrong'), { method: 'POST', body: '{}' })).status).toBe(403)
    const done = await call(action, { method: 'POST', body: '{}', headers: { 'content-type': 'application/json' } })
    expect([done.status, (await done.json() as any).message]).toEqual([200, 'Removed from your inbox'])
    expect((await inbox()).items).toEqual([])
  })

  it("puts comments on the owner's posts into the inbox, with a status page", async () => {
    await env.FILES.put('feed.json', jsonFeed([{ id: 'p-12', content_text: 'Is RSS the better social network?' }], {
      _submissions: { url: COMMENTS, republish: 'no', policies: { comments: { minLength: 2 } } },
    }))
    const src = 'https://bob.example/comments.json'
    web.set(src, { body: jsonFeed([{ id: 'c-1', content_text: 'Agreed.', authors: [{ name: 'Bob' }], _source: { inReplyTo: `${ORIGIN}/feed.json#p-12` } }]) })
    const res = await send(COMMENTS, `${src}#c-1`, `${ORIGIN}/feed.json#p-12`)
    expect(res.status).toBe(201)
    const status = res.headers.get('location')!
    expect(status).toMatch(new RegExp(`^${COMMENTS}/status/s-[\\w-]{16}$`))
    await settle()
    expect((await (await call(status)).json() as any).status).toBe('success')
    expect((await inbox()).items.map((i: any) => [i._inbox.type, i.authors[0].name])).toEqual([['submission', 'Bob']])
    expect(await (await env.FILES.get('feed.json'))!.text()).not.toContain('Agreed')
    expect((await call(`${COMMENTS}/status/s-AAAAAAAAAAAAAAAA`)).status).toBe(404)
    await env.FILES.delete('feed.json')
  })

  it('can be switched off', async () => {
    useEnv({ ...env, MENTIONS: 'false', COMMENTS: 'false' })
    try {
      const c = await (await call('/personal-storage.json')).json() as any
      expect([c.mention_endpoint, c.comment_endpoint, c.well_known_paths.some((e: any) => e.path == '/pups/private/inbox.json')]).toEqual([undefined, undefined, false])
      const hm = await (await call('/.well-known/host-meta.json')).json() as any
      expect(hm.links.map((l: any) => l.rel), JSON.stringify(hm)).toEqual(['https://bigwide.net/ns/personal-storage', 'https://bigwide.net/ns/identity-keys'])
      expect((await send(MENTION, 'https://bob.example/f.json#1', `${ORIGIN}/`)).status).toBe(404)
      expect((await send(COMMENTS, 'https://bob.example/f.json#1', `${ORIGIN}/feed.json#p-12`)).status).toBe(404)
    } finally {
      useEnv(undefined)
    }
  })
})

describe('forwarded mentions', () => {
  const SENDERS = '/pups/private/mention-senders.json', KEY = SENDERS.slice(1)
  const ACME = 'https://acme.example.org/'
  const forward = (source: string, via: string) =>
    call(MENTION, { method: 'POST', body: form({ source, target: via, via }), headers: { origin: 'https://masthead.example' } })
  const queued = () => (runInDurableObject as any)(stub(), (o: any) => o.queueCount())
  const senders = async () => await (await env.FILES.get(KEY))?.json()
  const mentionsPage = (fields: Record<string, string>) => call('/pups/mention-settings', { method: 'POST', body: form({ password: PASSWORD, ...fields }) })
  const app = registerClient('senders-app.example')
  afterAll(() => env.FILES.delete(KEY))

  it('declare the list of senders as a private path with its consent text, while mentions are on', async () => {
    const c = await (await call('/personal-storage.json')).json() as any
    expect(c.well_known_paths).toContainEqual({ path: SENDERS })
    const page = await (await call(authorizeUrl(app, `write:${SENDERS}`, (await pkce()).challenge))).text()
    expect(page).toContain('the sites that may forward mentions to you (<code>/pups/private/mention-senders.json</code>)')
    useEnv({ ...env, MENTIONS: 'false' })
    try {
      expect((await (await call('/personal-storage.json')).json() as any).well_known_paths).not.toContainEqual({ path: SENDERS })
      expect((await call('/pups/mention-settings')).status).toBe(404)
    } finally {
      useEnv(undefined)
    }
  })

  it('take only a valid list of senders in a PUT', async () => {
    const token = (await connect(app, `write:${SENDERS}`)).access_token
    const many = JSON.stringify(Array.from({ length: 101 }, (_, i) => `s${i}.example`))
    for (const body of ['{}', '"acme.example.org"', 'no json', '["Acme.example.org"]', '["acme.example.org:8443"]', `["${ACME}"]`, many, '["acme.example.org","acme.example.org"]']) {
      const r = await put(SENDERS, token, body)
      expect([r.status, (await r.json() as any).error], body).toEqual([400, 'invalid_request'])
    }
    expect(await env.FILES.head(KEY)).toBeNull()
    expect((await put(SENDERS, token, '["acme.example.org","twowaves.example"]')).status).toBe(201)
    expect(await senders()).toEqual(['acme.example.org', 'twowaves.example'])
  })

  it('are accepted from a listed sender and delivered with via, and refused at once from any other', async () => {
    await env.FILES.put(KEY, '["acme.example.org"]')
    const src = 'https://bob.example/acme.json'
    web.set(src, { headers: { 'content-type': 'application/feed+json' }, body: jsonFeed([{ id: 'p-1', content_text: 'Welcome, @acme.example.org!' }]) })
    const before = await queued()
    const refused = await forward(`${src}#p-1`, 'https://other.example/')
    expect([refused.status, (await refused.json() as any).error]).toEqual([403, 'sender_not_allowed'])
    expect(await queued()).toBe(before)
    expect((await forward(`${src}#p-1`, ACME)).status).toBe(202)
    await settle()
    expect((await inbox()).items.find((i: any) => i._inbox.source == `${src}#p-1`)._inbox).toMatchObject({ type: 'mention', target: ACME, via: ACME })
    await env.FILES.put(KEY, 'no json')
    expect((await forward(`${src}#p-1`, ACME)).status).toBe(403)
  })

  it('come from the senders that the owner adds and removes on the mentions page', async () => {
    await env.FILES.delete(KEY)
    expect(await (await call('/pups/mention-settings')).text()).toContain('<a href="/pups/mention-settings" aria-current="page">Mentions</a>')
    let html = await (await mentionsPage({ add_sender: '1', sender: ' https://TwoWaves.example/ ' })).text()
    expect(html).toContain('twowaves.example may now forward mentions to you.')
    expect(html).toContain('<h2 id="senders-heading">Allowed senders</h2>')
    await mentionsPage({ add_sender: '1', sender: 'acme.example.org' })
    expect(await senders()).toEqual(['twowaves.example', 'acme.example.org'])
    for (const sender of ['not a host', 'acme.example.org:8443', 'tim.example.com']) {
      const r = await mentionsPage({ add_sender: '1', sender })
      expect([r.status, (await r.text()).includes(`value="${sender}"`)], sender).toEqual([400, true])
    }
    expect((await mentionsPage({ add_sender: '1', sender: 'x.example', password: 'wrong' })).status).toBe(401)
    html = await (await mentionsPage({ remove_sender: 'twowaves.example' })).text()
    expect(html).toContain('twowaves.example can no longer forward mentions to you.')
    expect(html).toContain('<button type="submit" name="remove_sender" value="acme.example.org">Remove</button>')
    expect(await senders()).toEqual(['acme.example.org'])
  })
})

describe('the homepage', () => {
  afterAll(() => homepage({ webpup: 'remove' }))

  it('/ forwards to the owner pages at /pups/ while there is none', async () => {
    const res = await call('/', { redirect: 'manual' })
    expect([res.status, res.headers.get('location')]).toEqual([303, '/pups/'])
    const start = await (await call('/pups/')).text()
    expect(start).toContain('Your domain has no homepage yet')
    expect(start).toContain('<a href="/pups/homepage">Install webpup</a>')
    expect(await (await call('/pups/homepage')).text()).toContain('<a href="/pups/homepage" aria-current="page">Homepage</a>')
    expect((await call('/p/about')).status).toBe(404)
    expect((await call('/webpup-config.json')).status).toBe(404)
  })

  it('lists the themes with their thumbnails, for the owner', async () => {
    expect(await (await call('/pups/homepage')).text()).not.toContain('name="theme"')
    expect((await homepage({ password: 'wrong', show: '1' })).status).toBe(401)
    const page = await (await homepage({ show: '1' })).text()
    expect(page).toContain('<input type="radio" name="theme" value="default" checked>')
    expect(page).toContain('<img src="/pups/assets/themes/night.jpg"')
    expect(page).toContain('<input type="checkbox" name="theme_selector" value="1">')
    expect(page).not.toContain('Remove webpup')
    const jpg = await call('/pups/assets/themes/night.jpg')
    expect([jpg.status, jpg.headers.get('content-type')]).toEqual([200, 'image/jpeg'])
    expect((await call('/pups/assets/themes/..%2Fnight.jpg')).status).toBe(404)
  })

  it('installs webpup with a theme and the theme browser, changes it, and removes it', async () => {
    const prop = 'https://bigwide.net/ns/post-url-template'
    expect(await (await homepage({ webpup: 'install', theme: 'night', theme_selector: '1', pups_badge: '1' })).text()).toContain('webpup is now the homepage of tim.example.com.')
    const home = await call('/')
    const html = await home.text()
    expect([home.status, home.headers.get('content-type'), home.headers.get('content-security-policy')]).toEqual([200, 'text/html; charset=utf-8', null])
    expect(html).toContain('<meta name="generator" content="webpup">')
    expect(await (await call('/p/feed/photos/post/3')).text()).toBe(html)
    expect(await (await call('/index.html')).text()).toBe(html)
    expect((await call('/', { headers: { 'if-none-match': home.headers.get('etag')! } })).status).toBe(304)
    expect((await call('/webpups.js')).headers.get('content-type')).toBe('text/javascript; charset=utf-8')
    expect(await (await call('/theme.css')).text()).toMatch(/^\/\* webpup theme: night\./)
    expect((await call('/webpup-themes/paper.css')).status).toBe(200)
    expect(await (await call('/webpup-config.json')).json())
      .toEqual({ 'theme-selector': true, 'pups-badge': true, 'settings-url': `${ORIGIN}/pups/homepage`, 'owner-link': `${ORIGIN}/pups/` })
    expect((await call('/pups-badge.png')).headers.get('content-type')).toBe('image/png')
    expect((await (await call('/.well-known/host-meta.json')).json() as any).properties[prop]).toBe(`${ORIGIN}/p/{feed}/post/{index}`)
    expect(await (await call('/pups/')).text()).toContain('Your homepage is <a href="https://tim.example.com/">webpup</a>')

    const page = await (await homepage({ show: '1' })).text()
    expect(page).toContain('<input type="radio" name="theme" value="night" checked>')
    expect(page).toContain('<input type="checkbox" name="theme_selector" value="1" checked>')
    expect(page).toContain('Remove webpup')

    expect(await (await homepage({ webpup: 'install', theme: 'default' })).text()).toContain('Saved.')
    expect((await call('/theme.css')).ok).toBe(true)
    expect((await call('/webpup-themes/paper.css')).status).toBe(404)
    expect((await homepage({ webpup: 'install', theme: '../config' })).status).toBe(400)

    expect(await (await homepage({ webpup: 'remove' })).text()).toContain('webpup was removed.')
    expect((await call('/', { redirect: 'manual' })).status).toBe(303)
    expect((await (await call('/.well-known/host-meta.json')).json() as any).properties?.[prop]).toBeUndefined()
  })

  it("serves the owner's own index.html from the bucket instead, and explains how", async () => {
    expect(await (await homepage({ show: '1' })).text()).toContain('put a file <code>index.html</code> into the top level of this server’s R2 bucket')
    await homepage({ webpup: 'install', theme: 'night' })
    await env.FILES.put('index.html', '<h1>Tim</h1>')
    try {
      const home = await call('/')
      expect([await home.text(), home.headers.get('content-type')]).toEqual(['<h1>Tim</h1>', 'text/html; charset=utf-8'])
      expect(await (await call('/index.html')).text()).toBe('<h1>Tim</h1>')
      expect((await call('/p/feed/post/1')).status).toBe(404)
      expect((await call('/theme.css')).status).toBe(404)
      expect((await call('/files/index.html')).status).not.toBe(200)
      expect(await (await call('/pups/')).text()).toContain('Your homepage is your own')
      const page = await (await homepage({ show: '1' })).text()
      expect(page).toContain('To use webpup instead, delete that file.')
      expect(page).not.toContain('name="theme"')
      expect((await homepage({ webpup: 'install', theme: 'paper' })).status).toBe(200)
    } finally {
      await env.FILES.delete('index.html')
    }
    expect(await (await call('/theme.css')).text()).toMatch(/^\/\* webpup theme: night\./)
    await homepage({ webpup: 'remove' })
  })

  it('leaves the owner link out with WEBPUP_OWNER_LINK=false, and / to an existing website with ORIGIN_FALLBACK', async () => {
    await homepage({ webpup: 'install', theme: 'paper' })
    useEnv({ ...env, WEBPUP_OWNER_LINK: 'false' })
    try {
      expect(await (await call('/webpup-config.json')).json()).toEqual({ 'theme-selector': false, 'pups-badge': false, 'settings-url': `${ORIGIN}/pups/homepage` })
      useEnv({ ...env, ORIGIN_FALLBACK: 'true' })
      expect(await (await call('/pups/')).text()).toContain('Your homepage is your own website')
      expect(await (await call('/pups/homepage', { method: 'POST', body: form({ password: PASSWORD, show: '1' }) })).text()).not.toContain('name="theme"')
    } finally {
      useEnv(undefined)
    }
  })
})
