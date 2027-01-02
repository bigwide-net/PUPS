import { env } from 'cloudflare:workers'
import { beforeAll, describe, expect, it } from 'vitest'
import { HOST_META_KEY } from '../src/hostmeta'
import { bearer, call, connect, mockClientFetch, ORIGIN, registerClient, setupOwner } from './helpers'

/** The host-meta endpoint's action `set-links` with the scope `profile-links` (PUPS, Profile links). */

const NS = 'https://bigwide.net/ns/'
const WEB = `${NS}web-link`, PROFILE = `${NS}profile-link`, FEED = `${NS}feed`
const app = registerClient('links-app.example')
let token: string, other: string

beforeAll(async () => {
  mockClientFetch()
  await setupOwner()
  token = (await connect(app, 'identify profile-links')).access_token
  other = (await connect(app, 'write:/.well-known/about.md write:/feed.json')).access_token
})

const edit = async (body: object, t = token) =>
  (await call('/pups/host-meta', { method: 'POST', body: JSON.stringify(body), headers: bearer(t, { 'content-type': 'application/json' }) })).status
const set = (links: unknown, previous: unknown, t = token) => edit({ action: 'set-links', links, previous }, t)
const links = async () => (await (await call('/.well-known/host-meta.json')).json() as any).links
const write = (l: object[]) => env.FILES.put(HOST_META_KEY, JSON.stringify({ links: l }))

describe('set-links', () => {
  it('is announced as a scope', async () => {
    expect((await (await call('/personal-storage.json')).json() as any).scopes_supported).toContain('profile-links')
  })

  it('replaces the web and profile links in one list and touches nothing else', async () => {
    const me = { rel: 'me', href: 'https://a.example/' }, feed = { rel: FEED, href: `${ORIGIN}/feed.json` }
    const shop = { rel: WEB, href: 'https://shop.example/a', type: 'text/html', titles: { default: 'Shop' }, properties: { x: 'y' } }
    await write([me, shop, feed, { rel: PROFILE, href: 'https://old.example/' }])
    const wanted = [{ rel: PROFILE, href: 'https://New.example', titles: { default: 'Editor at' } }, { rel: WEB, href: shop.href, titles: { default: 'My shop' } }]
    expect(await set(wanted, [shop.href, 'https://old.example/'])).toBe(204)
    expect(await links()).toEqual([me, { rel: PROFILE, href: 'https://new.example/', titles: { default: 'Editor at' } }, { ...shop, titles: { default: 'My shop' } }, feed])
    // The app's view is out of date.
    expect(await set([], [shop.href, 'https://new.example/'])).toBe(409)
    expect(await set([], ['https://new.example/', shop.href])).toBe(204)
    expect(await links()).toEqual([me, feed])
  })

  it('takes no other rel, and no bad links', async () => {
    await write([])
    const href = 'https://elsewhere.example/'
    for (const rel of [FEED, `${NS}pages`, `${NS}identity-keys`, `${NS}personal-storage`, `${NS}former-profile`, `${NS}backup`, `${NS}mention`, 'me', undefined])
      expect(await set([{ rel, href }], []), rel).toBe(403)
    for (const link of [
      { rel: WEB, href: 'javascript:alert(1)' }, { rel: WEB, href: 'https://u:p@x.example/' }, { rel: WEB }, { rel: WEB, href, properties: {} },
      { rel: WEB, href, titles: { default: 'a\nb' } }, { rel: PROFILE, href: 'http://x.example/' }, { rel: PROFILE, href: 'https://x.example/a' },
      { rel: PROFILE, href: 'https://x.example:8443/' }, { rel: PROFILE, href: 'https://127.0.0.1/' }, null, 'x',
    ]) expect(await set([link], []), JSON.stringify(link)).toBe(400)
    expect(await set([{ rel: WEB, href }, { rel: WEB, href }], [])).toBe(400)
    expect(await set([{ rel: WEB, href }], undefined)).toBe(400)
    expect(await set(Array.from({ length: 51 }, (_, i) => ({ rel: WEB, href: `${href}${i}` })), [])).toBe(413)
    expect(await links()).toEqual([])
  })

  it('needs its scope, which allows nothing else', async () => {
    await write([])
    const href = 'https://elsewhere.example/'
    expect(await set([{ rel: WEB, href }], [], other)).toBe(403)
    // External targets stay refused everywhere else, with either grant.
    for (const t of [token, other]) {
      for (const rel of [WEB, PROFILE, FEED]) expect(await edit({ action: 'add', rel, href }, t), rel).toBe(403)
      expect(await edit({ action: 'set-property', property: `${NS}avatar`, value: href }, t)).toBe(403)
    }
    expect(await edit({ action: 'set-property', property: `${NS}name`, value: 'x' })).toBe(403)
    expect(await links()).toEqual([])
  })
})
