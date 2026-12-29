import { SHARE_LIMIT, shareCounter, SHARES_DIR } from 'pups-feeds'
import { describe, expect, it } from 'vitest'
import { inboxSummary, mentionEndpoint, processQueue, shareLinks } from '../src'
import { setupComments, WELL_KNOWN } from './comments-setup'
import { feedDoc, inbox, MENTION, ORIGIN, webmention } from './helpers'

const TARGET = `${ORIGIN}/feed.json#p-12`
const card = (classes: string, href = TARGET) => `<blockquote class="${classes}" cite="https://alice.pups.test/p/12">` +
  `<p><strong><a class="u-url p-name" href="https://alice.pups.test/p/12" data-feed-href="${href}">Is RSS the better social network?</a></strong></p>` +
  '</blockquote>'

describe('shareLinks', () => {
  it('finds the links to feed items with the kind of their card', () => {
    expect(shareLinks(`${card('sharing-card h-cite u-repost-of')}<p>Good one.</p>`)).toEqual([{ href: TARGET, kind: 'share' }])
    expect(shareLinks(card('h-cite sharing-card u-quotation-of'))).toEqual([{ href: TARGET, kind: 'quote' }])
    expect(shareLinks(card('sharing-card h-cite'))).toEqual([{ href: TARGET, kind: 'link' }])
    // A plain link, and an h-cite without the marker, are links.
    expect(shareLinks(`<p>As <a href="https://alice.pups.test/p/12" data-feed-href='${TARGET}'>Alice wrote</a>.</p>`)).toEqual([{ href: TARGET, kind: 'link' }])
    expect(shareLinks(card('h-cite u-repost-of'))).toEqual([{ href: TARGET, kind: 'link' }])
    // Entities are decoded; links without data-feed-href don't count; the publication's feed link is a link too.
    expect(shareLinks('<a href="x" data-feed-href="https://a.example/feed.json?x=1&amp;y=2#p&#45;1">x</a><a href="https://b.example/">b</a>'))
      .toEqual([{ href: 'https://a.example/feed.json?x=1&y=2#p-1', kind: 'link' }])
    // The nearest card counts; after it is closed, the outer one; comments are skipped.
    expect(shareLinks(`<blockquote class="sharing-card h-cite u-repost-of"><blockquote class="other">${card('sharing-card h-cite u-quotation-of', 'https://x/f.json#1')}` +
      `<a data-feed-href="https://x/f.json#2">2</a></blockquote><!-- <a data-feed-href="https://x/f.json#3"> --></blockquote><a data-feed-href="https://x/f.json#4">4</a>`))
      .toEqual([{ href: 'https://x/f.json#1', kind: 'quote' }, { href: 'https://x/f.json#2', kind: 'share' }, { href: 'https://x/f.json#4', kind: 'link' }])
  })
})

/** The owner's kept main feed with the post p-12, and the share counter; Bob's feed shares it with `html`. */
async function setupShares() {
  const t = await setupComments()
  t.r.shares = shareCounter({
    host: t.host, wellKnown: WELL_KNOWN, ownerPath: url => t.r.feeds.ownerPath(url), withLock: (_, fn) => fn(),
    write: async c => {
      for (const f of c.files) t.files.set(f.path, f.text)
      for (const p of c.deletes) t.files.delete(p)
    },
  })
  expect((await t.app.post({ id: 'p-12', title: 'Is RSS the better social network?', content_html: '<p>I think so.</p>' })).status).toBe(201)
  const bob = (html: string, extra: Record<string, unknown> = {}, host = 'bob.example') => t.web.set(`https://${host}/feed.json`, feedDoc([{
    id: 's-1', authors: [{ name: 'Bob' }], url: `https://${host}/s/1`, content_html: html, _source: { accounts: { socialspec: `@${host}` } }, ...extra,
  }]))
  const mention = async (host = 'bob.example') => {
    const res = (await mentionEndpoint(webmention(MENTION, `https://${host}/feed.json#s-1`, TARGET), t.r))!
    if (res.status == 202) await processQueue(t.r)
    return res
  }
  const archived = () => t.stored('/feed/feed.000000.json').items.find((i: any) => i.id == 'p-12')
  return { ...t, bob, mention, archived }
}

describe('shares (Sharing and Linking)', () => {
  it('are counted in the post and delivered to the inbox as such, once per source, and withdrawn when the source is gone', async () => {
    const t = await setupShares()
    // A share in Bob's own feed answers the post too (Sharing and Linking "inReplyTo"); the card makes it a share, not
    // a reply.
    t.bob(`${card('sharing-card h-cite u-repost-of')}<p>Worth reading.</p>`, { _source: { accounts: { socialspec: '@bob.example' }, inReplyTo: TARGET } })
    expect((await t.mention()).status).toBe(202)
    const [item] = inbox(t.files).items
    expect(item._inbox).toMatchObject({ type: 'share', source: 'https://bob.example/feed.json#s-1', target: TARGET })
    expect(item._actions.actions[0].text).toBe('Share from @bob.example.')
    expect([t.post()._shares, t.archived()._shares]).toEqual([{ count: 1 }, { count: 1 }])
    expect((await inboxSummary(t.r))!.mentions).toBe(1)

    // The same source again changes nothing.
    await t.mention()
    expect([t.post()._shares, inbox(t.files).items.length]).toEqual([{ count: 1 }, 1])

    // An app's edit of the post keeps the server's count, and ignores the app's.
    expect((await t.app.post({ id: 'p-12', title: 'Is RSS the better social network?', content_html: '<p>I still think so.</p>', _shares: { count: 9 } })).status).toBe(200)
    expect([t.post().content_html, t.post()._shares, t.archived()._shares]).toEqual(['<p>I still think so.</p>', { count: 1 }, { count: 1 }])

    // Once the sharing post is gone, the share is withdrawn.
    t.web.set('https://bob.example/feed.json', { status: 410, body: '' })
    await t.mention()
    expect([t.post()._shares, t.archived()._shares, inbox(t.files).items, t.files.has(`${SHARES_DIR}/feed/0.json`)]).toEqual([undefined, undefined, [], false])
  })

  it('take the kind of the card, also on HTML pages; a removed link withdraws the share', async () => {
    const t = await setupShares()
    t.bob(`<p>As <a href="https://alice.pups.test/p/12" data-feed-href="${TARGET}">Alice wrote</a>, …</p>`)
    await t.mention()
    expect(inbox(t.files).items.map((i: any) => i._inbox.type)).toEqual(['link'])
    expect(t.post()._shares).toEqual({ count: 1 })
    // A share and a link of the same post: the share wins.
    t.bob(`${card('sharing-card h-cite')}${card('sharing-card h-cite u-repost-of')}`)
    await t.mention()
    expect(inbox(t.files).items.map((i: any) => i._inbox.type)).toEqual(['share'])
    t.bob('<p>Nothing to see.</p>')
    await t.mention()
    expect([inbox(t.files).items, t.post()._shares]).toEqual([[], undefined])

    t.web.set('https://carol.example/q/1', {
      status: 200, headers: { 'content-type': 'text/html' },
      body: `<html><body><article class="h-entry"><div class="e-content">${card('sharing-card h-cite u-quotation-of')}<p>So true.</p></div></article></body></html>`,
    })
    const res = (await mentionEndpoint(webmention(MENTION, 'https://carol.example/q/1', TARGET), t.r))!
    expect(res.status).toBe(202)
    await processQueue(t.r)
    expect(inbox(t.files).items.map((i: any) => i._inbox.type)).toEqual(['quote'])
    expect(t.post()._shares).toEqual({ count: 1 })
  })

  it('stop at the limit: new shares are dropped, and the count stays capped', async () => {
    const t = await setupShares()
    const src = (host: string) => `https://${host}/feed.json#s-1`
    t.files.set(`${SHARES_DIR}/feed/0.json`, JSON.stringify({ sources: Array.from({ length: SHARE_LIMIT }, (_, i) => src(`s${i}.example`)) }))
    // A new share is accepted, but processing drops it.
    t.bob(card('sharing-card h-cite u-repost-of'))
    expect((await t.mention()).status).toBe(202)
    expect(inbox(t.files)).toBeUndefined()
    expect(t.post()._shares).toBeUndefined()
    // A counted source that is gone is removed through the endpoint as usual; the count stays "100+".
    t.web.set('https://s0.example/feed.json', { status: 410, body: '' })
    expect((await t.mention('s0.example')).status).toBe(202)
    expect([inbox(t.files)?.items ?? [], t.post()._shares, t.archived()._shares]).toEqual([[], { count: '100+' }, { count: '100+' }])
    const record = JSON.parse(t.files.get(`${SHARES_DIR}/feed/0.json`)!)
    expect([record.sources.length, record.sources.includes(src('s0.example')), record.capped]).toEqual([SHARE_LIMIT - 1, false, true])
    // Bob's share is still dropped.
    await t.mention()
    expect([inbox(t.files)?.items ?? [], t.post()._shares]).toEqual([[], { count: '100+' }])
  })

  it('leave plain replies alone', async () => {
    const t = await setupShares()
    // A link to another item is no share of the target.
    t.bob('<p>Yes, <a href="https://x.example/" data-feed-href="https://x.example/feed.json#a">see also</a>.</p>',
      { _source: { accounts: { socialspec: '@bob.example' }, inReplyTo: TARGET } })
    await t.mention()
    expect(inbox(t.files).items.map((i: any) => i._inbox.type)).toEqual(['reply'])
    expect(t.post()._shares).toBeUndefined()
  })
})
