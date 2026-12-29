import { beforeAll, describe, expect, it } from 'vitest'
import { api, call, jsonFeed, mentionable, mockFetch, register, runAlarm, sql, web } from './helpers'

const HOST = 'reader.downread.test'
const MENTION = `https://${HOST}/pups/mention`
const send = (source: string, target: string) =>
  call(MENTION, { method: 'POST', body: new URLSearchParams({ source, target }), headers: { origin: 'https://bob.example' } })
const inbox = async () => (await api('GET', '/users/r-1/inbox')).body

beforeAll(async () => {
  mockFetch()
  await register('r-1', 'reader', 'Rita Reader')
})

describe('the inbox', () => {
  it('is an empty PUPS Inbox feed at first', async () => {
    const { status, body, res } = await api('GET', '/users/r-1/inbox')
    expect([status, res.headers.get('content-type')]).toEqual([200, 'application/feed+json; charset=utf-8'])
    expect(body).toMatchObject({ title: 'Inbox', _inbox: { writer: 'pups', categories: ['mentions'] }, items: [] })
    expect(body.home_page_url).toBeUndefined()
    expect(body._actions.templates.dismiss.action).toMatch(new RegExp(`^https://${HOST}/pups/inbox/action\\?id=\\{id\\}&key=[\\w-]{32}$`))
    expect((await api('GET', '/users/nobody/inbox')).status).toBe(404)
  })

  it('gets mentions by name, checked after the response, and dismisses them with the feed action', async () => {
    const pre = await call(MENTION, { method: 'OPTIONS' })
    expect([pre.status, pre.headers.get('access-control-allow-origin'), pre.headers.get('access-control-allow-methods')]).toEqual([204, '*', 'POST, OPTIONS'])
    web.set('https://bob.example/feed.json', { body: jsonFeed([{ id: 'b-1', title: 'Hello', content_text: `Thanks, @${HOST}!`, authors: [{ name: 'Bob' }] }]) })
    const res = await send('https://bob.example/feed.json#b-1', `https://${HOST}/`)
    expect([res.status, res.headers.get('access-control-allow-origin')]).toEqual([202, '*'])
    await runAlarm(HOST)
    const feed = await inbox()
    const item = feed.items[0]
    expect([item.title, item.authors[0].name, item._inbox.type, item._inbox.source]).toEqual(['Hello', 'Bob', 'mention', 'https://bob.example/feed.json#b-1'])

    const action = feed._actions.templates.dismiss.action.replace('{id}', encodeURIComponent(item.id))
    expect((await call(action.replace(/key=[\w-]+/, 'key=wrong'), { method: 'POST', body: '{}' })).status).toBe(403)
    const done = await call(action, { method: 'POST', body: '{}', headers: { 'content-type': 'application/json' } })
    expect([done.status, done.headers.get('access-control-allow-origin')]).toEqual([200, '*'])
    expect((await inbox()).items).toEqual([])
  })

  it('has a confirmation page for readers without actions, and is dismissed through the API too', async () => {
    web.set('https://carol.example/feed.json', { body: jsonFeed([{ id: 'c-1', content_text: `Hi @${HOST}` }]) })
    await send('https://carol.example/feed.json#c-1', `https://${HOST}/`)
    await runAlarm(HOST)
    const item = (await inbox()).items[0]
    const link = /href="([^"]+)">Dismiss</.exec(item.content_html)![1]!.replace(/&amp;/g, '&')
    expect(await (await call(link)).text()).toContain('Dismiss this mention?')
    expect((await api('POST', '/users/r-1/inbox/dismiss', { id: 'm-nothingnothing00' })).status).toBe(404)
    expect((await api('POST', '/users/r-1/inbox/dismiss', { id: '../m-nothing' })).status).toBe(400)
    expect((await api('POST', '/users/r-1/inbox/dismiss', { id: item.id })).body).toEqual({})
    expect((await inbox()).items).toEqual([])
  })

  it('ignores posts that don\'t name the id', async () => {
    web.set('https://dave.example/feed.json', { body: jsonFeed([{ id: 'd-1', content_text: 'Nothing to see' }]) })
    expect((await send('https://dave.example/feed.json#d-1', `https://${HOST}/`)).status).toBe(202)
    await runAlarm(HOST)
    expect((await inbox()).items).toEqual([])
    expect((await send('https://dave.example/feed.json#d-1', 'https://other.example/')).status).toBe(400)
  })

  it('gets replies to posts, also after they went offline', async () => {
    web.set('https://blog.example/feed.json', { body: jsonFeed([{ id: 'p-1', content_text: 'A post' }]) })
    mentionable('blog.example')
    const { source, url } = (await api('POST', '/users/r-1/posts', { markdown: 'My comment', target: 'https://blog.example/feed.json#p-1' })).body
    await sql(HOST, 'UPDATE posts SET expires_at = ? WHERE id = ?', Date.now() - 1, url.slice(-16))
    await runAlarm(HOST)
    expect((await call(url)).status).toBe(410)
    web.set('https://erin.example/feed.json', { body: jsonFeed([{ id: 'e-1', content_text: 'I disagree', _source: { inReplyTo: source } }]) })
    expect((await send('https://erin.example/feed.json#e-1', source)).status).toBe(202)
    await runAlarm(HOST)
    expect((await inbox()).items.map((i: any) => [i._inbox.type, i._inbox.target])).toEqual([['reply', source]])
    await api('POST', '/users/r-1/inbox/dismiss', { id: (await inbox()).items[0].id })
  })

  it('gets mentions from other ids, which the Worker delivers to itself', async () => {
    await register('r-2', 'writer', 'Walt Writer')
    const r = await api('POST', '/users/r-2/posts', { markdown: `Hello @${HOST}`, target: `https://${HOST}/` })
    expect(r.body.delivery).toMatchObject({ protocol: 'mention', endpoint: MENTION, status: 202 })
    await runAlarm(HOST)
    expect((await inbox()).items.map((i: any) => [i._inbox.source, i.authors[0].name])).toEqual([[r.body.source, 'Walt Writer']])
  })
})
