import { env } from 'cloudflare:workers'
import { beforeAll, describe, expect, it } from 'vitest'
import { api, call, jsonFeed, mentionable, mockFetch, register, runAlarm, sql, useVars, web } from './helpers'

const OLD = 'old-name.downread.test'
const NEW = 'new-name.downread.test'
const rename = (userId: string, body: Record<string, unknown>) => api('POST', `/users/${userId}/rename`, body)
const inbox = async (userId: string) => (await api('GET', `/users/${userId}/inbox`)).body
const REDIRECT = 'https://bigwide.net/ns/redirect-profile'
const metaOf = (host: string) => call(`https://${host}/.well-known/host-meta.json`)
const meta = async (host: string): Promise<any> => (await metaOf(host)).json()
const former = (m: any) => m.links.filter((l: any) => l.rel == 'https://bigwide.net/ns/former-profile').map((l: any) => l.href)

beforeAll(() => mockFetch())

describe('renaming an id', () => {
  it('moves the inbox, keeps the old name taken, and serves its online posts until they expire', async () => {
    await register('n-1', 'old-name', 'Nora')
    web.set('https://bob.example/feed.json', { body: jsonFeed([{ id: 'b-1', content_text: `Hi @${OLD}` }]) })
    await call(`https://${OLD}/pups/mention`, { method: 'POST', body: new URLSearchParams({ source: 'https://bob.example/feed.json#b-1', target: `https://${OLD}/` }) })
    await runAlarm(OLD)
    web.set('https://blog.example/feed.json', { body: jsonFeed([{ id: 'p-1', content_text: 'A post' }]) })
    mentionable('blog.example')
    const { url } = (await api('POST', '/users/n-1/posts', { markdown: 'A comment', target: 'https://blog.example/feed.json#p-1' })).body

    const r = await rename('n-1', { name: 'New-Name' })
    expect(r.status, JSON.stringify(r.body)).toBe(200)
    expect(r.body).toMatchObject({ userId: 'n-1', name: 'new-name', host: NEW, displayName: 'Nora', renamedAt: expect.any(String) })
    expect(Date.parse(r.body.nextRenameAt) - Date.parse(r.body.renamedAt)).toBe(28 * 86400_000)
    expect((await api('GET', '/users/n-1')).body).toMatchObject({ host: NEW, nextRenameAt: r.body.nextRenameAt })

    // The inbox moved along, with its actions on the new host.
    const feed = await inbox('n-1')
    expect(feed.items.map((i: any) => i._inbox.source)).toEqual(['https://bob.example/feed.json#b-1'])
    const action = feed._actions.templates.dismiss.action as string
    expect(action.startsWith(`https://${NEW}/pups/inbox/action?`)).toBe(true)
    expect(feed.items[0].content_html).toContain(`https://${NEW}/pups/inbox/dismiss?`)
    expect(feed.items[0].content_html).not.toContain(`https://${OLD}/pups/`)
    const done = await call(action.replace('{id}', encodeURIComponent(feed.items[0].id)), { method: 'POST', body: '{}' })
    expect(done.status).toBe(200)
    expect((await inbox('n-1')).items).toEqual([])

    // The new host is the id now; the old one serves only the post that is still online.
    expect((await (await call(`https://${NEW}/.well-known/host-meta.json`)).json() as any).links[0].href).toBe(`https://${NEW}/pups/mention`)
    expect(await meta(OLD)).toEqual({ properties: { [REDIRECT]: `https://${NEW}/` } })
    expect(former(await meta(NEW))).toEqual([`https://${OLD}/`])
    for (const path of ['/pups/jwks.json', '/pups/mention', '/pups/inbox/dismiss'])
      expect((await call(`https://${OLD}${path}`, path == '/pups/mention' ? { method: 'POST' } : {})).status, path).toBe(404)
    expect((await call(url)).status).toBe(200)
    expect((await api('GET', '/names/old-name')).body.reason).toBe('taken')
    expect((await register('n-2', 'old-name')).body.error).toBe('name_taken')

    // When the post expires, only the redirect is left.
    await sql(OLD, 'UPDATE posts SET expires_at = ?, keep_until = ?', Date.now() - 1, Date.now() - 1)
    await runAlarm(OLD)
    expect((await call(url)).status).toBe(404)
    expect(await sql(OLD, 'SELECT key FROM kv')).toEqual([{ key: 'profile' }])
    expect(await meta(OLD)).toEqual({ properties: { [REDIRECT]: `https://${NEW}/` } })
    const row = await (env as any).DIRECTORY.prepare('SELECT moved_to, deleted_at FROM users WHERE host = ?').bind(OLD).first()
    expect(row).toMatchObject({ moved_to: NEW, deleted_at: expect.any(Number) })
  })

  it('works once in RENAME_INTERVAL_DAYS', async () => {
    await register('n-3', 'often')
    expect((await api('GET', '/users/n-3')).body.nextRenameAt).toBeUndefined()
    expect((await rename('n-3', { name: 'often-2' })).status).toBe(200)
    const again = await rename('n-3', { name: 'often-3' })
    expect([again.status, again.body.error]).toEqual([429, 'rename_too_soon'])
    expect(Date.parse(again.body.nextRenameAt)).toBeGreaterThan(Date.now() + 27 * 86400_000)
    await (env as any).DIRECTORY.prepare('UPDATE users SET renamed_at = ? WHERE user_id = ? AND deleted_at IS NULL')
      .bind(Date.now() - 29 * 86400_000, 'n-3').run()
    expect((await rename('n-3', { name: 'often-3' })).body.host).toBe('often-3.downread.test')
    useVars({ RENAME_INTERVAL_DAYS: '0' })
    expect((await rename('n-3', { name: 'often-4', domain: 'ids.example' })).body.host).toBe('often-4.ids.example')
    useVars()
  })

  it('leads every old name straight to the current one, until it is given away or the id is deleted', async () => {
    useVars({ RENAME_INTERVAL_DAYS: '0', NAME_RELEASE_DAYS: '1' })
    const host = (n: string) => `${n}.downread.test`
    await register('m-1', 'chain-1')
    expect(former(await meta(host('chain-1')))).toEqual([])
    for (const name of ['chain-2', 'chain-3']) expect((await rename('m-1', { name })).status).toBe(200)
    for (const old of ['chain-1', 'chain-2']) expect((await meta(host(old))).properties[REDIRECT]).toBe(`https://${host('chain-3')}/`)
    expect(former(await meta(host('chain-3'))).sort()).toEqual([`https://${host('chain-1')}/`, `https://${host('chain-2')}/`])

    // A released name that another user takes is no former name any more, and doesn't redirect.
    await (env as any).DIRECTORY.prepare('UPDATE users SET deleted_at = 1 WHERE host = ?').bind(host('chain-1')).run()
    expect((await register('m-2', 'chain-1', 'Mia')).status).toBe(201)
    expect((await meta(host('chain-1'))).properties).toEqual({ 'https://bigwide.net/ns/name': 'Mia' })
    expect(former(await meta(host('chain-3')))).toEqual([`https://${host('chain-2')}/`])

    // Deleting the id ends the redirects.
    expect((await api('DELETE', '/users/m-1')).status).toBe(204)
    for (const h of ['chain-2', 'chain-3']) expect((await metaOf(host(h))).status).toBe(404)
    expect((await metaOf(host('chain-1'))).status).toBe(200)
    useVars()
  })

  it('checks the new name like a registration', async () => {
    await register('n-4', 'picky')
    await register('n-5', 'occupied')
    const tries: [Record<string, unknown>, number, string][] = [
      [{ name: 'picky' }, 400, 'same_name'], [{ name: 'occupied' }, 409, 'name_taken'], [{ name: 'www' }, 400, 'reserved_name'],
      [{ name: 'x' }, 400, 'invalid_name'], [{ name: 'fine-name', domain: 'evil.example' }, 400, 'invalid_domain'],
    ]
    for (const [body, status, error] of tries) {
      const r = await rename('n-4', body)
      expect([r.status, r.body.error], JSON.stringify(body)).toEqual([status, error])
    }
    expect((await rename('nobody', { name: 'fine-name' })).status).toBe(404)
    expect((await api('GET', '/users/n-4')).body.host).toBe('picky.downread.test')
  })
})
