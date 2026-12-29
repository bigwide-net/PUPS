import { beforeAll, describe, expect, it } from 'vitest'
import { api, call, jsonFeed, mockFetch, register, runAlarm, sql, web } from './helpers'

/** Forwarded mentions (Mentions "Forwarded mentions"): org.example forwards the mentions it receives to the id. */

const HOST = 'member.downread.test'
const ORG = 'https://org.example/'
const PATH = '/users/s-1/mention-senders'
const forward = (source: string, via = ORG) => call(`https://${HOST}/pups/mention`, {
  method: 'POST', body: new URLSearchParams({ source, target: ORG, via }), headers: { origin: 'https://org.example' },
})
const inbox = async () => (await api('GET', '/users/s-1/inbox')).body

beforeAll(async () => {
  mockFetch()
  await register('s-1', 'member', 'Mia Member')
})

describe('the senders of forwarded mentions', () => {
  it('are none at first, and are replaced with PUT', async () => {
    expect(await api('GET', PATH)).toMatchObject({ status: 200, body: [] })
    expect(await api('PUT', PATH, ['org.example', 'b.example.com'])).toMatchObject({ status: 200, body: ['org.example', 'b.example.com'] })
    expect((await api('GET', PATH)).body).toEqual(['org.example', 'b.example.com'])
    expect((await api('PUT', PATH, [])).body).toEqual([])
    expect((await api('GET', PATH)).body).toEqual([])
  })

  it('must be at most 100 distinct host names', async () => {
    const many = Array.from({ length: 101 }, (_, i) => `h${i}.example`)
    for (const b of [{ senders: [] }, 'org.example', ['Org.example'], ['org.example:8443'], ['localhost'], ['https://org.example/'], [1], many,
      ['org.example', 'org.example']]) {
      const r = await api('PUT', PATH, b)
      expect([r.status, r.body.error], JSON.stringify(b).slice(0, 50)).toEqual([400, 'invalid_request'])
    }
    expect((await api('PUT', PATH, many.slice(1))).body).toHaveLength(100)
    const bad = await call(`https://downread.test/api/v1${PATH}`, { method: 'PUT', headers: { authorization: 'Bearer test-token' }, body: '[' })
    expect(bad.status).toBe(400)
    expect((await api('PUT', PATH, [])).status).toBe(200)
  })

  it('need the token and an id', async () => {
    for (const m of ['GET', 'PUT']) {
      expect((await api(m, PATH, m == 'PUT' ? [] : undefined, 'wrong')).status).toBe(401)
      expect((await api(m, '/users/nobody/mention-senders', m == 'PUT' ? [] : undefined)).status).toBe(404)
    }
    expect((await api('POST', PATH, [])).status).toBe(405)
  })

  it('decide which forwarded mentions the id takes', async () => {
    web.set('https://bob.example/feed.json', { body: jsonFeed([{ id: 'b-1', content_text: 'Congratulations, @org.example!', authors: [{ name: 'Bob' }] }]) })
    const refused = await forward('https://bob.example/feed.json#b-1')
    expect([refused.status, (await refused.json() as any).error]).toEqual([403, 'sender_not_allowed'])
    expect(await sql(HOST, 'SELECT key FROM queue')).toEqual([])

    await api('PUT', PATH, ['org.example'])
    expect((await forward('https://bob.example/feed.json#b-1', 'https://other.example/')).status).toBe(403)
    expect(await sql(HOST, 'SELECT key FROM queue')).toEqual([])
    const res = await forward('https://bob.example/feed.json#b-1')
    expect([res.status, res.headers.get('access-control-allow-origin')]).toEqual([202, '*'])
    await runAlarm(HOST)
    const [item] = (await inbox()).items
    expect(item._inbox).toMatchObject({ type: 'mention', source: 'https://bob.example/feed.json#b-1', target: ORG, via: ORG })
    expect(item.authors[0].name).toBe('Bob')
  })

  it('move along when the id is renamed', async () => {
    await api('PUT', PATH, ['org.example'])
    expect((await api('POST', '/users/s-1/rename', { name: 'member-2' })).status).toBe(200)
    expect((await api('GET', PATH)).body).toEqual(['org.example'])
  })
})
