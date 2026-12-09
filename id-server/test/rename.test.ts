import { env } from 'cloudflare:workers'
import { beforeAll, describe, expect, it } from 'vitest'
import { api, call, jsonFeed, mentionable, mockFetch, register, runAlarm, sql, useVars, web } from './helpers'

const OLD = 'old-name.downread.test'
const NEW = 'new-name.downread.test'
const rename = (userId: string, body: Record<string, unknown>) => api('POST', `/users/${userId}/rename`, body)
const inbox = async (userId: string) => (await api('GET', `/users/${userId}/inbox`)).body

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
    for (const path of ['/.well-known/host-meta.json', '/pups/mention', '/pups/inbox/dismiss'])
      expect((await call(`https://${OLD}${path}`, path == '/pups/mention' ? { method: 'POST' } : {})).status, path).toBe(404)
    expect((await call(url)).status).toBe(200)
    expect((await api('GET', '/names/old-name')).body.reason).toBe('taken')
    expect((await register('n-2', 'old-name')).body.error).toBe('name_taken')

    // When the post expires, the old host is deleted.
    await sql(OLD, 'UPDATE posts SET expires_at = ?, keep_until = ?', Date.now() - 1, Date.now() - 1)
    await runAlarm(OLD)
    expect((await call(url)).status).toBe(404)
    expect(await sql(OLD, "SELECT name FROM sqlite_master WHERE type = 'table'")).toEqual([])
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
