import { describe, expect, it } from 'vitest'
import {
  type AccessSync, accessOwner, autoApproves, checkAccess, commentFeeds, FeedError, type FeedHost, isDomain, postItem, putKeptFeed, readersOf, readersOfText, restrictedFeedFiles, setLinkAccess, syncAccess,
} from '../src'

// Restricted feeds (RFC-18).
const ORIGIN = 'https://tim.example.com'
const WELL_KNOWN = [{ path: '/feed.json', rels: ['https://bigwide.net/ns/feed'] }, { path: '/feed/', rels: ['https://bigwide.net/ns/feed'] }]
const access = (...domains: unknown[]) => ({ level: 'restricted', domains })
const body = (extra: object = {}) => ({ version: 'https://jsonfeed.org/version/1.1', title: 'Family', items: [], _pups: { pupsControlled: true }, ...extra })

function server(extra: Partial<FeedHost> = {}) {
  const files = new Map<string, string>()
  const host: FeedHost = {
    me: `${ORIGIN}/`, publicUrl: p => ORIGIN + p, pathFromPublicUrl: u => u.startsWith(ORIGIN + '/') ? u.slice(ORIGIN.length) : undefined,
    read: async p => files.get(p), postUrlTemplate: async () => undefined, now: () => Date.now(), ...extra,
  }
  const put = async (doc: unknown, path = '/feed.json') => {
    const c = await putKeptFeed(host, path, JSON.stringify(doc), files.get(path))
    c.files.forEach(f => files.set(f.path, f.text))
    return c
  }
  const post = async (item: any) => {
    const r = await postItem(host, '/feed.json', item, files.get('/feed.json'))
    r.committed!.files.forEach(f => files.set(f.path, f.text))
    return r
  }
  return { files, host, put, post, doc: (p = '/feed.json') => JSON.parse(files.get(p)!) }
}

describe('restricted feeds', () => {
  it('take host names as domains', () => {
    expect(['alice.example.com', 'xn--mller-kva.example', 'a.co'].every(isDomain)).toBe(true)
    for (const d of ['Alice.example.com', 'localhost', '127.0.0.1', 'a.example.com.', 'a.example.com:8443', 'https://a.example.com', 'müller.example', '-a.example', '', 7, null])
      expect(isDomain(d), String(d)).toBe(false)
  })

  it('count every doubt as restricted', () => {
    expect([{}, { _access: { level: 'public' } }].map(readersOf)).toEqual([undefined, undefined])
    expect([{ _access: null }, { _access: {} }, { _access: { level: 'secret', domains: ['a.example'] } }, { _access: access('a.example', 'B', 3) }].map(readersOf))
      .toEqual([[], [], ['a.example'], ['a.example']])
    expect([readersOfText('{"_access": oops'), readersOfText('oops'), readersOfText(undefined)]).toEqual([[], undefined, undefined])
  })

  it('refuse an _access that is not valid, and opening by omission', () => {
    const code = (doc: unknown, kept = true, stored?: string) => {
      try {
        checkAccess(doc, kept, stored)
      } catch (e) {
        return [(e as FeedError).status, (e as FeedError).code]
      }
    }
    for (const a of [null, [], 'x', {}, { level: 'secret' }, { level: 'restricted' }, access('A.example'), access(3), { level: 'public', domains: 'x' }, { ...access('a.example'), autoApprove: 'no' }, { level: 'public', autoApprove: null },
      access(...Array.from({ length: 101 }, (_, i) => `d${i}.example`))])
      expect(code({ _access: a }), JSON.stringify(a)?.slice(0, 60)).toEqual([400, 'invalid_access'])
    expect(code({ _access: access('a.example') }, false)).toEqual([400, 'invalid_access'])
    expect([code({}), code({ _access: { ...access(), autoApprove: false } }), code({ _access: { level: 'public' } }), code({}, false, '{}')]).toEqual(Array(4).fill(undefined))
    const stored = JSON.stringify({ _access: access() })
    expect([code({}, true, stored), code(undefined, false, stored), code({ _access: { level: 'public' } }, false, stored)]).toEqual(Array(3).fill([409, 'access_missing']))
    expect(code({ _access: { level: 'public' } }, true, stored)).toBeUndefined()
  })

  it('publish the comments of members without review by default', () => {
    const approves = (_access: unknown) => autoApproves(JSON.stringify(body({ _access })))
    expect([access('a.example'), { ...access(), autoApprove: true }].map(approves)).toEqual([true, true])
    expect([{ ...access(), autoApprove: false }, { ...access(), autoApprove: 'yes' }, { level: 'public', autoApprove: true }, { level: 'secret' }, null].map(approves)).toEqual(Array(5).fill(false))
    expect([autoApproves(undefined), autoApproves(JSON.stringify(body())), autoApproves('{"_access": oops')]).toEqual([false, false, false])
  })

  it('cover the feed file, its archives and comment feeds, in any case', () => {
    const owner = (p: string) => accessOwner(p, WELL_KNOWN)
    expect(['/feed.json', '/FEED.json', '/feed/feed.000001.json', '/feed/comments/3/x.json', '/Feed/Family.json', '/feed/family/Feed.000000.JSON', '/feed/family/comments/1.json'].map(owner))
      .toEqual(['/feed.json', '/feed.json', '/feed.json', '/feed.json', '/feed/family.json', '/feed/family.json', '/feed/family.json'])
    expect(['/feed/family/media/x.jpg', '/feed/images/a.png', '/appdata/a.example/feed.json'].map(owner)).toEqual([undefined, undefined, undefined])
    expect(accessOwner('/blog/x.json', [{ path: '/Blog/', rels: WELL_KNOWN[0]!.rels }])).toBe('/Blog/x.json')
  })

  it('keep the list in the feed file only, and name no hub', async () => {
    const t = server({ hub: `${ORIGIN}/pups/websub` })
    expect((await t.put(body({ _access: access('alice.example.com') }))).restricted).toBe(true)
    await t.post({ id: 'a', content_text: 'Hi' })
    expect([t.doc()._access.domains, t.doc().hubs, t.doc('/feed/feed.000000.json')._access]).toEqual([['alice.example.com'], undefined, { level: 'restricted' }])
    const c = await t.put({ ...t.doc(), _access: { level: 'public' } })
    expect([c.restricted, c.guard, t.doc().hubs.length, t.doc().items.length]).toEqual([false, undefined, 1, 1])
  })

  it('are restricted before new items are written', async () => {
    const t = server()
    const item = { id: 'secret', content_text: 'Secret' }
    const created = await t.put(body({ _access: access(), items: [item] }))
    expect([created.guard!.includes('Secret'), readersOfText(created.guard), JSON.parse(created.guard!)._pups.pupsControlled]).toEqual([false, [], true])
    // From here on it is restricted already.
    expect((await t.put({ ...t.doc(), title: 'Other', items: [{ id: 'b', content_text: 'B' }, ...t.doc().items] })).guard).toBeUndefined()

    const p = server()
    await p.put(body({ items: [{ id: 'old', content_text: 'Old' }] }))
    const c = await p.put({ ...p.doc(), _access: access('a.example'), items: [item, ...p.doc().items] })
    const guard = JSON.parse(c.guard!)
    expect([guard.items.map((i: any) => i.id), guard._access.domains, guard._archive.archive_url]).toEqual([['old'], ['a.example'], `${ORIGIN}/feed/feed.000000.json`])
  })

  it('refuse archives that the server did not make, wherever the link is', async () => {
    const t = server(), old = `${ORIGIN}/feed/old/2024.json`, refused = { status: 409, code: 'access_unsupported', message: expect.stringContaining(old) }
    t.files.set('/feed/old/2024.json', '{}')
    await expect(t.put(body({ _access: access(), next_url: old }))).rejects.toMatchObject(refused)
    // The oldest archive took over the link.
    t.files.set('/feed.json', JSON.stringify(body({ next_url: old, items: [{ id: 'a', content_text: 'A' }] })))
    await expect(t.put(body({ _access: access() }))).rejects.toMatchObject(refused)
    await t.put(t.doc())
    expect([t.doc().next_url, t.doc('/feed/feed.000000.json').next_url]).toEqual([undefined, old])
    await expect(t.put({ ...t.doc(), _access: access() })).rejects.toMatchObject(refused)
    t.files.delete('/feed/old/2024.json')
    expect((await t.put({ ...t.doc(), _access: access() })).sync).toBe(true)
  })

  it('mark their files in batches, the newest archive last', async () => {
    const paths = ['/feed/feed.000000.json', '/feed/feed.000001.json', '/feed/comments/1.json', '/feed/comments/1/c.json', '/feed/comments/2.json']
    const files = new Map(paths.map(p => [p, JSON.stringify(body())])), written: string[][] = []
    let job: AccessSync | undefined = { restricted: true, after: '' }
    while (job) {
      const now: string[] = []
      job = await syncAccess(job, paths, 2, async p => files.get(p), async (p, text) => { now.push(p), files.set(p, text) })
      written.push(now)
    }
    expect(written).toEqual([['/feed/comments/1.json', '/feed/comments/1/c.json'], ['/feed/comments/2.json', '/feed/feed.000000.json'], ['/feed/feed.000001.json']])
    expect([...files.values()].map(t => JSON.parse(t)._access)).toEqual(Array(5).fill({ level: 'restricted' }))
    // Not past a directory that wasn't listed.
    const some = (after: string) => syncAccess({ restricted: true, after }, ['/f/comments/1.json', '/f/comments/2/', '/f/feed.000000.json'], 5, async () => undefined, async () => {})
    expect([(await some(''))?.after, (await some('/f/comments/2/'))]).toEqual(['/f/comments/2/', undefined])
  })

  it('need a public URL on the owner’s domain', async () => {
    await expect(server({ publicUrl: p => `https://cdn.example${p}` }).put(body({ _access: access() }))).rejects.toMatchObject({ status: 409, code: 'access_unsupported' })
  })

  it('take their files along when deleted, but none of other feeds', async () => {
    const all = ['/feed/feed.000000.json', '/feed/photos/feed.000000.json', '/feed/photos.json', '/feed/images/x.png', '/feed/comments/1.json', '/feed/comments/1/c.json',
      '/pups/private/reactions/feed/1.json', '/pups/private/reactions/feed/photos/1.json', '/pups/private/shares/feed/2.json']
    const list = async (dir: string, deep = false) => all.filter(p => p.startsWith(dir) && (deep || !p.slice(dir.length).includes('/')))
    expect(await restrictedFeedFiles('/feed.json', JSON.stringify(body({ _access: access() })), list))
      .toEqual(['/feed/feed.000000.json', '/feed/comments/1.json', '/feed/comments/1/c.json', '/pups/private/reactions/feed/1.json', '/pups/private/shares/feed/2.json'])
    expect(await restrictedFeedFiles('/feed.json', JSON.stringify(body()), list)).toBeUndefined()
  })

  it('say who may comment', async () => {
    const t = server()
    await t.put(body({ _access: access('alice.example.com') }))
    await t.put(body(), '/feed/open.json')
    const f = commentFeeds({ host: t.host, wellKnown: WELL_KNOWN, ownerPath: t.host.pathFromPublicUrl, withLock: (_, fn) => fn(), write: async () => {} })
    const target = `${ORIGIN}/feed/feed.000000.json#a`
    expect(await Promise.all(['alice.example.com', 'tim.example.com', 'bob.example.net'].map(h => f.refuses(target, h)))).toEqual([false, false, true])
    expect(await f.refuses(`${ORIGIN}/feed/open.json#a`, 'bob.example.net')).toBe(false)
    expect([await f.restricted(target), await f.restricted(`${ORIGIN}/feed/open.json#a`), await f.restricted('https://x.example/')]).toEqual(['/feed.json', undefined, undefined])
  })

  it('set and remove the property of links', () => {
    const link: any = { rel: 'x', properties: { a: 'b' } }
    expect([setLinkAccess(link, true), setLinkAccess(link, true), link.properties]).toEqual([true, false, { a: 'b', 'https://bigwide.net/ns/access': 'restricted' }])
    const bare: any = { rel: 'x' }
    expect([setLinkAccess(bare, false), setLinkAccess(bare, true), setLinkAccess(bare, false), bare]).toEqual([false, true, true, { rel: 'x' }])
  })
})
