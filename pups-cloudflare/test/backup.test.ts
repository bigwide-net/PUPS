import { beforeAll, describe, expect, it } from 'vitest'
import { bearer, call, connect, form, mockClientFetch, ORIGIN, PASSWORD, registerClient, setupOwner } from './helpers'

/** /pups/backup-settings: the backup links in host-meta.json (Site Profiles "Backup files"). */

const REL = 'https://bigwide.net/ns/backup'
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
