import { env } from 'cloudflare:workers'
import { describe, expect, it } from 'vitest'
import { api, call, register, useVars } from './helpers'

describe('the API', () => {
  it('needs one of the tokens', async () => {
    expect((await api('GET', '/names/somebody', undefined, 'wrong')).status).toBe(401)
    const res = await call('https://downread.test/api/v1/names/somebody')
    expect([res.status, res.headers.get('www-authenticate')]).toEqual([401, 'Bearer'])
    expect((await api('GET', '/names/somebody', undefined, 'old-token')).status).toBe(200)
    useVars({ API_TOKENS: '' })
    expect((await api('GET', '/names/somebody')).status).toBe(503)
    useVars()
  })

  it('is served at the apex of each domain only', async () => {
    expect((await call('https://ids.example/api/v1/names/somebody', { headers: { authorization: 'Bearer test-token' } })).status).toBe(200)
    expect((await call('https://tim.downread.test/api/v1/names/somebody', { headers: { authorization: 'Bearer test-token' } })).status).toBe(404)
    expect((await call('https://other.example/api/v1/names/somebody', { headers: { authorization: 'Bearer test-token' } })).status).toBe(404)
    expect((await call('http://downread.test/api/v1/names/x', { redirect: 'manual' })).status).toBe(301)
  })
})

describe('names', () => {
  it('are checked quickly', async () => {
    const check = async (name: string, q = '') => (await api('GET', `/names/${name}${q}`)).body
    expect(await check('Quick-Check')).toEqual({ name: 'quick-check', host: 'quick-check.downread.test', available: true })
    for (const name of ['ab', 'a--b', '-abc', 'abc-', 'a.bc', 'xn--abc', 'é-abc', 'a'.repeat(31)]) expect((await check(encodeURIComponent(name))).reason, name).toBe('invalid')
    expect(await check('www')).toMatchObject({ available: false, reason: 'reserved' })
    expect(await check('quick', '?domain=ids.example')).toMatchObject({ host: 'quick.ids.example', available: true })
    expect((await api('GET', '/names/quick?domain=evil.example')).status).toBe(400)
    // Names that pose as staff or as the service, and patterns in RESERVED_NAMES.
    for (const name of ['admin-tim', 'tim-admin', 'adminbob', 'downreadfan', 'tim-support', 'the-moderator-x', 'official-news'])
      expect((await check(name)).reason, name).toBe('reserved')
    for (const name of ['badminton', 'supporting', 'modest', 'timsupport']) expect((await check(name)).available, name).toBe(true)
    useVars({ RESERVED_NAMES: 'Quick, team-*' })
    expect(await check('quick')).toMatchObject({ reason: 'reserved' })
    expect(await check('team-blue')).toMatchObject({ reason: 'reserved' })
    expect((await check('teams')).available).toBe(true)
    useVars()
  })
})

describe('ids', () => {
  it('are registered once per name and per user, looked up, changed and deleted', async () => {
    const r = await register('u-1', 'Tim', '  Tim  Example ')
    expect([r.status, r.body]).toEqual([201, {
      userId: 'u-1', name: 'tim', domain: 'downread.test', host: 'tim.downread.test', displayName: 'Tim Example', description: '', createdAt: expect.any(String),
    }])
    expect((await api('GET', '/names/tim')).body).toMatchObject({ available: false, reason: 'taken' })
    expect([(await register('u-1', 'tim2')).body.error, (await register('u-2', 'tim')).body.error]).toEqual(['user_exists', 'name_taken'])
    expect((await register('u-2', 'tim', 'Tim', { domain: 'ids.example' })).body.host).toBe('tim.ids.example')
    expect((await register('u-3', 'www')).body.error).toBe('reserved_name')
    expect((await register('u-3', 'x')).body.error).toBe('invalid_name')
    expect((await api('POST', '/users', { userId: 'u-3', name: 'nobody' })).status).toBe(400)
    for (const userId of ['', 'u/3', 'u 3', 'u-3\u202e', 'u'.repeat(129)])
      expect((await api('POST', '/users', { userId, name: 'nobody', displayName: 'Nobody' })).status, userId).toBe(400)
    expect((await api('GET', `/names/${encodeURIComponent('<b>x</b>')}`)).body).toEqual({ available: false, reason: expect.any(String), message: expect.any(String) })

    expect((await api('GET', '/users/u-1')).body).toMatchObject({ host: 'tim.downread.test', displayName: 'Tim Example' })
    expect((await api('GET', '/users/nobody')).status).toBe(404)
    const changed = await api('PATCH', '/users/u-1', { displayName: 'Tim E.', description: 'Reads a lot.' })
    expect(changed.body).toMatchObject({ displayName: 'Tim E.', description: 'Reads a lot.' })
    expect((await api('PATCH', '/users/u-1', { displayName: 'x'.repeat(101) })).status).toBe(400)
    const hm = await (await call('https://tim.downread.test/.well-known/host-meta.json')).json() as any
    expect(hm).toEqual({
      links: [
        { rel: 'https://bigwide.net/ns/mention', href: 'https://tim.downread.test/pups/mention' },
        {
          rel: 'https://bigwide.net/ns/identity-keys', type: 'application/jwk-set+json', href: 'https://tim.downread.test/pups/jwks.json',
          properties: { 'https://bigwide.net/ns/issuer': 'https://tim.downread.test' },
        },
      ],
      properties: { 'https://bigwide.net/ns/name': 'Tim E.', 'https://bigwide.net/ns/summary': 'Reads a lot.' },
    })

    expect((await api('DELETE', '/users/u-1')).status).toBe(204)
    expect((await api('GET', '/users/u-1')).status).toBe(404)
    expect((await api('DELETE', '/users/u-1')).status).toBe(404)
    expect((await call('https://tim.downread.test/.well-known/host-meta.json')).status).toBe(404)
    expect((await api('GET', '/names/tim')).body.reason).toBe('taken')
    expect((await register('u-1', 'tim')).body.error).toBe('name_taken')
    expect((await register('u-1', 'tim-again')).status).toBe(201)
  })

  it('free the name of a deleted id after NAME_RELEASE_DAYS', async () => {
    await register('u-10', 'released')
    await api('DELETE', '/users/u-10')
    useVars({ NAME_RELEASE_DAYS: '1' })
    expect((await api('GET', '/names/released')).body.available).toBe(false)
    await (env as any).DIRECTORY.prepare('UPDATE users SET deleted_at = ? WHERE host = ?').bind(Date.now() - 86400_000 - 1, 'released.downread.test').run()
    expect((await api('GET', '/names/released')).body.available).toBe(true)
    const r = await register('u-11', 'released', 'Someone else')
    expect(r.status).toBe(201)
    expect((await (await call('https://released.downread.test/.well-known/host-meta.json')).json() as any).properties['https://bigwide.net/ns/name']).toBe('Someone else')
    useVars()
  })

  it('live in the jurisdiction of JURISDICTION', async () => {
    // workerd has no jurisdictions, so this checks that the restricted namespace is the one that is used.
    const asked: string[] = []
    useVars({ JURISDICTION: ' EU ', USERS: { jurisdiction: (j: string) => (asked.push(j), (env as any).USERS) } } as any)
    try {
      expect((await register('u-20', 'european')).status).toBe(201)
      expect((await call('https://european.downread.test/.well-known/host-meta.json')).status).toBe(200)
    } finally {
      useVars()
    }
    expect(asked).toEqual(['eu', 'eu'])
  })

  it('answer 404 for hosts that are no ids', async () => {
    for (const url of ['https://nobody-here.downread.test/.well-known/host-meta.json', 'https://www.downread.test/', 'https://a.b.downread.test/', 'https://downread.test/'])
      expect((await call(url)).status, url).toBe(404)
  })
})
