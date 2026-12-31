import { beforeAll, describe, expect, it } from 'vitest'
import { bearer, call, connect, form, mockClientFetch, ORIGIN, PASSWORD, registerClient, setupOwner } from './helpers'

/** /pups/backup-settings: the backup links in host-meta.json (Site Profiles "Backup files"). */

const NS = 'https://bigwide.net/ns/'
const REL = `${NS}backup`
const FILE = 'https://tim.github.io/backup.json'
const save = (fields: Record<string, string>, password = PASSWORD) => call('/pups/backup-settings', { method: 'POST', body: form({ password, ...fields }) })
const add = (url: string) => save({ add_backup: '1', backup_url: url })
const links = async () => ((await (await call('/.well-known/host-meta.json')).json() as any).links as any[])
const backups = async () => (await links()).filter(l => l.rel == REL)

beforeAll(async () => {
  mockClientFetch()
  await setupOwner()
})

describe('backup page', () => {
  it('adds and removes links to backup files, with the owner\'s confirmation', async () => {
    const before = await links()
    const locked = await call('/pups/backup-settings')
    expect(await locked.text()).toContain('<a href="/pups/backup-settings" aria-current="page">Backup</a>')
    expect((await save({ add_backup: '1', backup_url: FILE }, 'wrong password!')).status).toBe(401)
    expect(await backups()).toEqual([])

    const html = await (await add(` ${FILE} `)).text()
    expect(html).toContain(`name="remove_backup" value="${FILE}"`)
    expect(html).toContain('&quot;subject&quot;: &quot;https://tim.example.com/&quot;')
    await add(FILE)
    expect(await links()).toEqual([...before, { rel: REL, type: 'application/json', href: FILE }])

    expect((await save({ remove_backup: FILE })).status).toBe(200)
    expect(await links()).toEqual(before)
  })

  it('refuses addresses that can\'t be a backup, and more than 10', async () => {
    for (const url of ['', 'backup.json', 'http://tim.github.io/b.json', 'https://me:pw@tim.github.io/b.json', `${FILE}#x`, `${ORIGIN}/b.json`, 'https://sub.tim.example.com/b.json']) {
      const r = await add(url)
      expect(r.status, url).toBe(400)
      expect(await r.text()).toContain('role="alert"')
    }
    for (let i = 0; i < 10; i++) expect((await add(`https://b${i}.example/backup.json`)).status).toBe(200)
    expect((await add('https://b10.example/backup.json')).status).toBe(400)
    expect(await backups()).toHaveLength(10)
  })

  it('redirects the profile to a new domain, and stops that', async () => {
    const redirect = async () => (await (await call('/.well-known/host-meta.json')).json() as any).properties?.[`${NS}redirect-profile`]
    expect((await save({ set_redirect: '1', redirect_domain: 'new.example' }, 'wrong password!')).status).toBe(401)
    expect(await redirect()).toBeUndefined()
    const html = await (await save({ set_redirect: '1', redirect_domain: ' New.example ' })).text()
    expect(html).toContain('This profile redirects to <strong>new.example</strong>')
    expect(await redirect()).toBe('https://new.example/')
    // It would be a circle.
    const refused = await save({ add_former: '1', former_domain: 'new.example' })
    expect([refused.status, (await refused.text()).includes('Stop the redirect first')]).toEqual([400, true])
    expect((await save({ remove_redirect: '1' })).status).toBe(200)
    expect(await redirect()).toBeUndefined()
  })

  it('adds and removes former domains', async () => {
    const before = await links()
    expect(await (await save({ add_former: '1', former_domain: 'https://old.example/' })).text()).toContain('name="remove_former" value="https://old.example/"')
    await save({ add_former: '1', former_domain: '@old.example' })
    expect(await links()).toEqual([...before, { rel: `${NS}former-profile`, href: 'https://old.example/' }])
    expect((await save({ remove_former: 'https://old.example/' })).status).toBe(200)
    expect(await links()).toEqual(before)
  })

  it('refuses what isn\'t another domain, and shows it again', async () => {
    for (const domain of ['', 'example', '192.0.2.1', 'https://new.example/me', 'new.example:8443', 'me@new.example', 'tim.example.com', 'https://www.tim.example.com/'])
      for (const [button, field] of [['add_former', 'former_domain'], ['set_redirect', 'redirect_domain']]) {
        const r = await save({ [button!]: '1', [field!]: domain })
        expect(r.status, domain).toBe(400)
        expect(await r.text()).toContain(`name="${field}" value="${domain}"`)
      }
  })

  it('adds and removes former addresses of feeds, which apps can\'t change', async () => {
    const FEED = `${ORIGIN}/feed.json`, OLD = 'https://old.example/feed.json', PROP = `${NS}replaces`
    expect(await (await save({ show: '1' })).text()).toContain('lists no feeds yet')
    const t = await connect(registerClient('writer.example'), 'write:/feed.json')
    const register = (body = {}) => call('/pups/host-meta', {
      method: 'POST', headers: bearer(t.access_token, { 'content-type': 'application/json' }), body: JSON.stringify({ action: 'add', rel: `${NS}feed`, href: FEED, ...body }),
    })
    const link = async () => (await links()).find(l => l.href == FEED)
    const addOld = (url: string, feed = FEED) => save({ add_replaced: '1', replacing_feed: feed, replaced_url: url })
    expect((await register()).status).toBe(201)
    const before = await link()

    expect((await save({ add_replaced: '1', replacing_feed: FEED, replaced_url: OLD }, 'wrong password!')).status).toBe(401)
    expect(await (await addOld(` ${OLD} `)).text()).toContain(`name="remove_replaced" value="${FEED} ${OLD}"`)
    await addOld(OLD)
    await addOld('http://old.example/rss?a=1')
    expect((await link()).properties[PROP]).toBe(`${OLD} http://old.example/rss?a=1`)

    // The app registers its feed again: the owner's entry stays.
    expect((await register({ titles: { default: 'Blog' } })).status).toBe(201)
    expect([(await link()).titles.default, (await link()).properties[PROP]]).toEqual(['Blog', `${OLD} http://old.example/rss?a=1`])
    expect((await register({ properties: { [PROP]: 'https://evil.example/' } })).status).toBe(403)

    for (const url of ['', 'feed.json', 'old.example/feed.json', 'ftp://old.example/x', 'https://me:pw@old.example/x', `${OLD}#x`, `${ORIGIN}/old.json`]) {
      const r = await addOld(url)
      expect(r.status, url).toBe(400)
      expect(await r.text()).toContain(`name="replaced_url" value="${url}"`)
    }
    expect((await addOld(OLD, `${ORIGIN}/feed/other.json`)).status).toBe(400)

    for (const old of [OLD, 'http://old.example/rss?a=1']) expect((await save({ remove_replaced: `${FEED} ${old}` })).status).toBe(200)
    expect(await link()).toEqual({ ...before, titles: { default: 'Blog' } })
  })

  it('is the only way to move the profile: no app can', async () => {
    const t = await connect(registerClient('mover.example'), 'write:/appdata/mover.example/ write:/.well-known/about.md')
    const change = (body: object) => call('/pups/host-meta', {
      method: 'POST', headers: bearer(t.access_token, { 'content-type': 'application/json' }), body: JSON.stringify(body),
    })
    for (const rel of [REL, 'https://bigwide.net/ns/former-profile'])
      expect(await (await change({ action: 'add', rel, href: `${ORIGIN}/files/appdata/mover.example/b.json` })).json()).toMatchObject({ error: 'rel_not_allowed' })
    const r = await change({ action: 'set-property', property: 'https://bigwide.net/ns/redirect-profile', value: 'https://evil.example/' })
    expect([r.status, (await r.json() as any).error]).toEqual([403, 'property_not_allowed'])
  })
})
