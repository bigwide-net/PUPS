import { beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { api, call, jsonFeed, mentionable, mockFetch, posted, register, runAlarm, sql, useVars, web } from './helpers'

const HOST = 'poster.downread.test'
const GROUP = 'https://board.example/groups/g/posts.json'
const SUBMIT = 'https://board.example/groups/g/comment'
const post = (body: Record<string, unknown>) => api('POST', '/users/p-1/posts', body)

beforeAll(async () => {
  mockFetch()
  await register('p-1', 'poster', 'Pat Poster', { description: 'Likes feeds.' })
  web.set(GROUP, { headers: { 'content-type': 'application/feed+json' }, body: jsonFeed([{ id: 'p-1', content_text: 'Welcome' }], { _submissions: { url: SUBMIT } }) })
  web.set('https://board.example/groups/g/comments/p-1.json', {
    body: jsonFeed([{ id: 'c-1', content_text: 'A comment' }], { _pups: { inReplyTo: `${GROUP}#p-1` } }),
  })
  web.set(SUBMIT, () => Response.json({ status: 'waiting', guid: 'g-1', statusUrl: 'https://board.example/status/g-1' },
    { status: 201, headers: { location: '/status/g-1' } }))
})
beforeEach(() => void (posted.length = 0))

describe('posting to a feed that takes submissions (Feed Submissions)', () => {
  it('publishes a feed for 6 hours and submits it', async () => {
    const r = await post({ markdown: 'Hello **group**, see https://example.com', target: GROUP, title: 'Hi all' })
    expect(r.status, JSON.stringify(r.body)).toBe(201)
    const { url, source, expiresAt, delivery } = r.body
    expect(url).toMatch(/^https:\/\/poster\.downread\.test\/posts\/[\w-]{16}$/)
    expect(source).toBe(`${url}#${url.slice(-16)}`)
    expect(Date.parse(expiresAt) - Date.now()).toBeGreaterThan(5.9 * 3600_000)
    expect(delivery).toEqual({ protocol: 'submission', endpoint: SUBMIT, status: 201, statusUrl: 'https://board.example/status/g-1' })
    expect(posted).toEqual([{ url: SUBMIT, form: { source, target: GROUP } }])

    const res = await call(url)
    expect([res.status, res.headers.get('content-type'), res.headers.get('access-control-allow-origin')])
      .toEqual([200, 'application/feed+json; charset=utf-8', '*'])
    const feed = await res.json() as any
    expect(feed).toMatchObject({ title: 'Pat Poster', description: 'Likes feeds.', feed_url: url, _source: { accounts: { socialspec: '@poster.downread.test' } } })
    const item = feed.items[0]
    expect(item).toMatchObject({
      id: url.slice(-16), title: 'Hi all', authors: [{ name: 'Pat Poster' }],
      _source: { markdown: 'Hello **group**, see https://example.com', inReplyTo: GROUP, accounts: { socialspec: '@poster.downread.test' } },
    })
    expect(item.content_html).toBe('<p>Hello <strong>group</strong>, see <a href="https://example.com">https://example.com</a></p>')
  })

  it('cleans the Markdown it publishes, and passes on only clean HTTPS status pages', async () => {
    web.set(SUBMIT, () => Response.json({ status: 'waiting' }, { status: 201, headers: { location: 'javascript:alert(1)' } }))
    try {
      const r = await post({ markdown: 'Pay \u202egnp.exe\u0000 now', target: GROUP })
      expect(r.status, JSON.stringify(r.body)).toBe(201)
      expect(r.body.delivery).toEqual({ protocol: 'submission', endpoint: SUBMIT, status: 201 })
      const feed = await (await call(r.body.url)).json() as any
      expect(feed.items[0]._source.markdown).toBe('Pay gnp.exe now')
    } finally {
      web.set(SUBMIT, () => Response.json({ status: 'waiting', guid: 'g-1', statusUrl: 'https://board.example/status/g-1' },
        { status: 201, headers: { location: '/status/g-1' } }))
    }
  })

  it('finds the endpoint of the feed a comment feed belongs to, and sends no mentions of its own', async () => {
    mentionable('carol.example')
    const target = 'https://board.example/groups/g/comments/p-1.json#c-1'
    const r = await post({ markdown: 'Agreed, @carol.example!', target })
    expect([r.status, r.body.delivery?.endpoint]).toEqual([201, SUBMIT])
    await runAlarm(HOST)
    expect(posted.map(p => p.url)).toEqual([SUBMIT])
  })

  it('passes on what the endpoint refuses', async () => {
    web.set('https://picky.example/feed.json', { body: jsonFeed([{ id: '1' }], { _submissions: { url: 'https://picky.example/submit' } }) })
    web.set('https://picky.example/submit', () => Response.json({ type: 'too-short', message: 'Too short' }, { status: 400 }))
    const r = await post({ markdown: 'Hm.', target: 'https://picky.example/feed.json#1' })
    expect([r.status, r.body.error, r.body.message, r.body.delivery?.status]).toEqual([422, 'rejected', 'Too short', 400])
  })
})

describe('posting to other targets (Mentions)', () => {
  it('sends a webmention, and mentions by name to the hosts the post names', async () => {
    web.set('https://blog.example/feed.json', { body: jsonFeed([{ id: 'p-9', content_text: 'A post' }]) })
    mentionable('blog.example')
    mentionable('carol.example')
    const r = await post({ markdown: 'Nice post! cc @carol.example and @blog.example', target: 'https://blog.example/feed.json#p-9' })
    expect(r.body.delivery).toEqual({ protocol: 'mention', endpoint: 'https://blog.example/mention', status: 202, message: 'Accepted' })
    expect(posted).toEqual([{ url: 'https://blog.example/mention', form: { source: r.body.source, target: 'https://blog.example/feed.json#p-9' } }])
    await runAlarm(HOST)
    expect(posted.slice(1)).toEqual([{ url: 'https://carol.example/mention', form: { source: r.body.source, target: 'https://carol.example/' } }])
  })

  it('mentions a domain by name, without answering anything', async () => {
    mentionable('dave.example')
    const r = await post({ markdown: 'Hello @dave.example', target: 'https://dave.example/' })
    expect(r.body.delivery.protocol).toBe('mention')
    expect((await (await call(r.body.url)).json() as any).items[0]._source.inReplyTo).toBeUndefined()
  })

  it('refuses targets without an endpoint, and removes the post again', async () => {
    web.set('https://quiet.example/feed.json', { body: jsonFeed([{ id: '1' }]) })
    const r = await post({ markdown: 'Hello', target: 'https://quiet.example/feed.json#1' })
    expect([r.status, r.body.error]).toEqual([422, 'no_endpoint'])
    expect(await sql(HOST, "SELECT id FROM posts WHERE in_reply_to = 'https://quiet.example/feed.json#1'")).toEqual([])
    expect((await post({ markdown: 'Hello', target: 'https://gone.example/feed.json#1' })).body.error).toBe('target_unreachable')
    // A restricted feed: what the id posts would be public.
    for (const status of [401, 403]) {
      web.set('https://family.example/feed.json', { status, body: '{}' })
      const r = await post({ markdown: 'Hello', target: 'https://family.example/feed.json#1' })
      expect([r.status, r.body.error]).toEqual([422, 'target_restricted'])
    }
    expect(await sql(HOST, "SELECT id FROM posts WHERE in_reply_to = 'https://family.example/feed.json#1'")).toEqual([])
  })
})

describe('posts', () => {
  it('check their input', async () => {
    expect((await post({ markdown: '   ', target: GROUP })).body.error).toBe('invalid_content')
    expect((await post({ markdown: '![x](/relative.png)', target: GROUP })).body.error).toBe('invalid_content')
    expect((await post({ markdown: 'x', target: 'ftp://board.example/' })).body.error).toBe('invalid_target')
    expect((await post({ markdown: 'x', target: `https://${HOST}/posts/AAAAAAAAAAAAAAAA` })).body.error).toBe('invalid_target')
    expect((await post({ target: GROUP })).status).toBe(400)
    useVars({ MAX_POST_CHARS: '5' })
    expect((await post({ markdown: 'Too long', target: GROUP })).body.error).toBe('invalid_content')
    useVars()
  })

  it('go offline after POST_TTL_HOURS', async () => {
    const { url } = (await post({ markdown: 'Short-lived', target: GROUP })).body
    await runAlarm(HOST)
    expect((await call(url)).status).toBe(200)
    await sql(HOST, 'UPDATE posts SET expires_at = ? WHERE id = ?', Date.now() - 1, url.slice(-16))
    expect((await call(url)).status).toBe(410)
    await runAlarm(HOST)
    expect((await call(url)).status).toBe(410)
    expect((await call(`https://${HOST}/posts/AAAAAAAAAAAAAAAA`)).status).toBe(404)
  })

  it('are limited per hour', async () => {
    await register('p-2', 'busy')
    useVars({ POSTS_PER_HOUR: '2' })
    const busy = () => api('POST', '/users/p-2/posts', { markdown: 'Again', target: GROUP })
    expect([(await busy()).status, (await busy()).status, (await busy()).status]).toEqual([201, 201, 429])
    useVars()
  })
})
