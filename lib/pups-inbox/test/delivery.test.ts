import { describe, expect, it } from 'vitest'
import { type Feed, type Mention, mentionEndpoint, processQueue } from '../src'
import { feedDoc, inbox, MENTION, ORIGIN, testReceiver, webmention } from './helpers'

/** A delivery that records what it gets instead of writing the inbox, as a forwarding server does. */
function recorder() {
  const delivered = new Map<string, Mention>()
  const withdrawn: string[] = []
  return {
    delivered, withdrawn,
    delivery: {
      deliver: async (m: Mention) => void delivered.set(m.id, m),
      withdraw: async (id: string) => {
        withdrawn.push(id)
        return delivered.delete(id)
      },
    },
  }
}

const SRC = 'https://bob.example/feed.json'
const post = (extra: Record<string, unknown>) => ({
  id: 'p-81', url: 'https://bob.example/2026/feeds', title: 'Feeds are back', authors: [{ name: 'Bob' }],
  _source: { accounts: { socialspec: '@bob.example' } }, ...extra,
})

describe('a custom delivery', () => {
  it('gets verified mentions instead of the inbox, and withdraws them when they no longer verify', async () => {
    const { r, files, web } = await testReceiver()
    const rec = recorder()
    r.delivery = rec.delivery
    web.set(SRC, feedDoc([post({ content_html: '<p>Great talk by @alice.pups.test.</p>' })]))
    expect((await mentionEndpoint(webmention(MENTION, `${SRC}#p-81`, `${ORIGIN}/`), r))!.status).toBe(202)
    await processQueue(r)
    expect(inbox(files)).toBeUndefined()
    const [m] = [...rec.delivered.values()]
    expect(m).toMatchObject({ type: 'mention', source: `${SRC}#p-81`, target: `${ORIGIN}/`, author: 'Bob', account: '@bob.example' })
    expect(m!.id).toMatch(/^m-/)
    expect(m!.post.title).toBe('Feeds are back')

    web.set(SRC, feedDoc([post({ content_html: '<p>Great talk.</p>' })]))
    await mentionEndpoint(webmention(MENTION, `${SRC}#p-81`, `${ORIGIN}/`), r)
    await processQueue(r)
    expect([rec.withdrawn, rec.delivered.size]).toEqual([[m!.id], 0])
  })

  it('withdraws a mention whose post is gone', async () => {
    const { r, web } = await testReceiver()
    const rec = recorder()
    r.delivery = rec.delivery
    web.set(SRC, feedDoc([post({ content_html: '<p>Hi @alice.pups.test</p>' })]))
    await mentionEndpoint(webmention(MENTION, `${SRC}#p-81`, `${ORIGIN}/`), r)
    await processQueue(r)
    expect(rec.delivered.size).toBe(1)
    web.set(SRC, { status: 410, body: 'gone' })
    await mentionEndpoint(webmention(MENTION, `${SRC}#p-81`, `${ORIGIN}/`), r)
    await processQueue(r)
    expect(rec.delivered.size).toBe(0)
  })
})

describe('feeds on other hosts', () => {
  const TARGET_FEED = 'https://podcasts.example/acme/feed.json'
  const target = `${TARGET_FEED}#ep-3`

  async function setup() {
    const t = await testReceiver()
    const rec = recorder()
    t.r.delivery = rec.delivery
    t.web.set(TARGET_FEED, feedDoc([{ id: 'ep-3', title: 'Episode 3', content_html: '<p>Hi</p>' }]))
    t.web.set(SRC, feedDoc([post({ content_html: '<p>Great episode!</p>', _source: { accounts: { socialspec: '@bob.example' }, inReplyTo: target } })]))
    return { ...t, rec }
  }

  it("aren't the owner's by default, so replies to them are dropped", async () => {
    const { r, rec } = await setup()
    await mentionEndpoint(webmention(MENTION, `${SRC}#p-81`, target), r)
    await processQueue(r)
    expect(rec.delivered.size).toBe(0)
  })

  it('count as the owner\'s when ownsFeed says so, and replies to their items are delivered', async () => {
    const { r, rec } = await setup()
    const asked: Feed[] = []
    r.ownsFeed = async feed => {
      asked.push(feed)
      return feed.url == TARGET_FEED
    }
    await mentionEndpoint(webmention(MENTION, `${SRC}#p-81`, target), r)
    await processQueue(r)
    expect(asked.map(f => f.url)).toEqual([TARGET_FEED])
    const [m] = [...rec.delivered.values()]
    expect(m).toMatchObject({ type: 'reply', source: `${SRC}#p-81`, target, author: 'Bob' })
    expect(m!.id).toMatch(/^r-/)
  })
})
