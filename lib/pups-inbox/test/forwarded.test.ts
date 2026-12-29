import { describe, expect, it } from 'vitest'
import { isSenderHost, mentionEndpoint, processQueue } from '../src'
import { feedDoc, inbox, MENTION, ORIGIN, testReceiver } from './helpers'

/** Forwarded mentions (Mentions "Forwarded mentions"): acme.example forwards its mentions to Alice. */

const ACME = 'https://acme.example/'
const SRC = 'https://bob.example/feed.json'
const post = (extra: Record<string, unknown>) => ({
  id: 'p1', url: 'https://bob.example/p1', authors: [{ name: 'Bob' }], _source: { accounts: { socialspec: '@bob.example' } }, ...extra,
})
const forward = (source: string, target: string, via = ACME) => new Request(MENTION, {
  method: 'POST', headers: { 'content-type': 'application/x-www-form-urlencoded' }, body: new URLSearchParams({ source, target, via }),
})

async function receiver(senders = ['acme.example']) {
  const t = await testReceiver()
  t.r.senders = async () => senders
  return t
}

const body = async (res: Response | undefined) => [res!.status, await res!.json() as { error: string; message: string }] as const

describe('forwarded mentions', () => {
  it('are refused at once from a sender not in the list, and by receivers without a list', async () => {
    const { r, jobs } = await receiver(['other.example'])
    const [status, json] = await body(await mentionEndpoint(forward(`${SRC}#p1`, ACME), r))
    expect([status, json.error]).toEqual([403, 'sender_not_allowed'])
    expect(jobs.size).toBe(0)
    delete r.senders
    expect((await mentionEndpoint(forward(`${SRC}#p1`, ACME), r))!.status).toBe(400)
  })

  it('need via as a root URL, and a target of via', async () => {
    const { r, jobs } = await receiver()
    for (const [via, target] of [['https://acme.example/x', ACME], ['http://acme.example/', ACME], ['https://acme.example:8443/', ACME],
      [ACME, 'https://other.example/'], [`${ORIGIN}/`, `${ORIGIN}/`]])
      expect((await mentionEndpoint(forward(`${SRC}#p1`, target!, via), r))!.status, `${via} ${target}`).toBe(400)
    expect(jobs.size).toBe(0)
  })

  it('are verified as the sender would, and delivered with via', async () => {
    const { r, files, web } = await receiver()
    web.set(SRC, feedDoc([post({ content_html: '<p>Congratulations, @acme.example!</p>' })]))
    expect((await mentionEndpoint(forward(`${SRC}#p1`, ACME), r))!.status).toBe(202)
    await processQueue(r)
    const [item] = inbox(files).items
    expect(item._inbox).toMatchObject({ type: 'mention', source: `${SRC}#p1`, target: ACME, via: ACME })
    expect(item.content_html).toContain('Mention from @bob.example, via acme.example.')
    // An edit that drops the handle removes it again.
    web.set(SRC, feedDoc([post({ content_html: '<p>Congratulations!</p>' })]))
    await mentionEndpoint(forward(`${SRC}#p1`, ACME), r)
    await processQueue(r)
    expect(inbox(files).items).toHaveLength(0)
  })

  it('drop a forged via: a source that names the owner, not the sender', async () => {
    const { r, files, web } = await receiver()
    web.set(SRC, feedDoc([post({ content_html: '<p>Hi @alice.pups.test</p>' })]))
    await mentionEndpoint(forward(`${SRC}#p1`, ACME), r)
    await processQueue(r)
    expect(inbox(files)?.items ?? []).toHaveLength(0)
  })

  it("count replies to the feeds that the sender's host-meta.json lists", async () => {
    const { r, files, web } = await receiver()
    const NEWS = 'https://cdn.acme-media.example/news.json'
    web.set('https://acme.example/.well-known/host-meta.json', { status: 200, headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ links: [{ rel: 'https://bigwide.net/ns/feed', href: NEWS }] }) })
    web.set(NEWS, feedDoc([{ id: 'n1', content_text: 'News' }]))
    web.set('https://elsewhere.example/f.json', feedDoc([{ id: 'x', content_text: 'Not acme' }]))
    web.set(SRC, feedDoc([
      post({ content_text: 'Good news', _source: { inReplyTo: `${NEWS}#n1` } }),
      post({ id: 'p2', content_text: 'Elsewhere', _source: { inReplyTo: 'https://elsewhere.example/f.json#x' } }),
    ]))
    await mentionEndpoint(forward(`${SRC}#p1`, `${NEWS}#n1`), r)
    await mentionEndpoint(forward(`${SRC}#p2`, 'https://elsewhere.example/f.json#x'), r)
    await processQueue(r)
    expect(inbox(files).items.map((i: any) => [i._inbox.type, i._inbox.source, i._inbox.via])).toEqual([['reply', `${SRC}#p1`, ACME]])
  })

  it('leave the inbox alone for a probe: an empty feed as source', async () => {
    const { r, files, web } = await receiver()
    const PROBE = 'https://masthead.acme.example/probe/k3x9'
    web.set(PROBE, feedDoc([]))
    expect((await mentionEndpoint(forward(PROBE, ACME), r))!.status).toBe(202)
    await processQueue(r)
    expect(inbox(files)?.items ?? []).toHaveLength(0)
  })

  it('are separate from the same mention sent directly', async () => {
    const { r, files, web } = await receiver()
    web.set(SRC, feedDoc([post({ content_html: '<p>@acme.example and @alice.pups.test</p>' })]))
    await mentionEndpoint(forward(`${SRC}#p1`, ACME), r)
    await mentionEndpoint(new Request(MENTION, { method: 'POST', body: new URLSearchParams({ source: `${SRC}#p1`, target: `${ORIGIN}/` }) }), r)
    await processQueue(r)
    expect(inbox(files).items.map((i: any) => i._inbox.via ?? null).sort()).toEqual([ACME, null])
  })
})

describe('isSenderHost', () => {
  it('takes lowercase host names with a dot, without port', () => {
    expect(['acme.example', 'xn--bcher-kva.example', 'a.b.cd'].map(isSenderHost)).toEqual([true, true, true])
    expect(['Acme.example', 'acme', 'acme.example:443', 'https://acme.example/', '', 3].map(isSenderHost)).toEqual([false, false, false, false, false, false])
  })
})
