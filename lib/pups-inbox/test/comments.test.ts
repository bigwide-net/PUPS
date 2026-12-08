import { isFeedPath, keptFileOwner } from 'pups-feeds'
import { describe, expect, it } from 'vitest'
import { commentEndpoint, commentStatusEndpoint, dismissPage, inboxActionEndpoint, processQueue } from '../src'
import { COMMENTS, feedDoc, inbox, ORIGIN, webmention } from './helpers'
import { setupComments, submissions, WELL_KNOWN } from './comments-setup'

// The PHP tests of comment feeds (pups-php/tests/comment_feed_test.php): the receiver with the kept feeds of pups-feeds.
const SOURCE_SPEC = 'https://github.com/bigwide-net/RFCs/blob/main/RFC-1-Source-for-JSON-Feeds.md'
const ids = (doc: any) => doc.items.map((i: any) => i.id)
const ownFeed = (items: unknown[]) => ({ version: 'https://jsonfeed.org/version/1.1', title: 'Mine', items })


/** The line that the server starts a comment on the post p-12 of the feed "Notes" with (RFC-4 "What is republished"). */
const BOB_LINE = '<p class="without-extension-source-inreplyto">In reply to <a href="https://bob.example/c/c-17">https://bob.example/c/c-17</a></p>'
const LINE = `<p class="without-extension-source-inreplyto">In reply to <a href="${ORIGIN}/feed.json#p-12">Notes</a></p>`

describe('comment feeds', () => {
  it('posts carry _source.comments while the feed takes comments here', async () => {
    const { app, post, stored } = await setupComments()
    await app.post({ id: 'p-12', content_text: 'Open', _source: { comments: { count: 99, feedUrl: 'https://x.example/' } } })
    await app.post({ id: 'p-13', content_text: 'Closed', _commenting: { allowComments: false } })
    expect(post()._source).toEqual({ about: SOURCE_SPEC, comments: { count: 0, total: 0 } })
    expect(post('p-13')._source).toBeUndefined()
    expect(post()._archive.index).toBe(0)

    // Off: the posts lose it, also in the archives; on again: they get it back.
    const { _submissions, ...off } = stored('/feed.json')
    await app.put(off)
    expect([post()._source, stored('/feed/feed.000000.json').items[1]._source]).toEqual([undefined, undefined])
    await app.put({ ...stored('/feed.json'), _submissions: submissions() })
    expect(stored('/feed/feed.000000.json').items[1]._source.comments).toEqual({ count: 0, total: 0 })

    // Another comment server keeps its own counts.
    await app.put({ ...stored('/feed.json'), _submissions: { ...submissions(), url: 'https://comments.example.org/mention' } })
    await app.post({ id: 'p-14', content_text: 'Elsewhere', _source: { comments: { count: 3, feedUrl: 'https://comments.example.org/14.json' } } })
    expect(post('p-14')._source.comments).toEqual({ count: 3, feedUrl: 'https://comments.example.org/14.json' })
    expect(post()._source).toBeUndefined()

    // "comments" is no feed name: /feed/comments/ holds the main feed's comment feeds.
    expect([isFeedPath('/feed/comments.json', WELL_KNOWN), keptFileOwner('/feed/comments/0.json', WELL_KNOWN), keptFileOwner('/feed/photos/comments/3.json', WELL_KNOWN)])
      .toEqual([false, '/feed.json', '/feed/photos.json'])
  })

  it('Publish Comment publishes the comment, counts it, and tells its author', async () => {
    const { r, files, t, web, app, stored, post, status, comment, action } = await setupComments({ allowEdit: true, allowDelete: true })
    await app.post({ id: 'p-12', title: 'Is RSS the better social network?', content_text: 'I think so.' })
    let statusUrl = await comment()
    expect((await status(statusUrl)).status).toBe('pending')
    const item = inbox(files).items[0]
    expect(item._actions.actions.map((a: any) => a.template ?? a.type)).toEqual(['display', 'approve', 'dismiss'])
    expect(item._actions.actions.map((a: any) => a.group)).toEqual(['origin', 'decide', 'decide'])
    expect(inbox(files)._actions.templates.approve).toMatchObject({ label: 'Publish Comment', style: 'major' })
    expect(item.content_html).toContain(`>Comment from @bob.example.</a></p><p class="without-extension-actions"><a href="${ORIGIN}/pups/inbox/approve?`)
    expect(item.content_html).toContain(`>Publish Comment</a></p><p class="without-extension-actions"><a href="${ORIGIN}/pups/inbox/dismiss?`)

    const res = await action(item.id, 'approve')
    const address = `${ORIGIN}/feed/comments/0.json#${item.id}`
    expect([res.status, (await res.json()).actions]).toEqual([200, [{ type: 'display', text: 'Comment published.', url: address }]])
    expect(inbox(files).items).toEqual([])
    expect(await status(statusUrl)).toEqual({ status: 'success', pubDate: item._inbox.postDate, pubUrl: address, guid: item.id })
    const feed = stored('/feed/comments/0.json')
    expect([feed.title, feed.feed_url, feed.home_page_url]).toEqual(['Comments on “Is RSS the better social network?”', `${ORIGIN}/feed/comments/0.json`, `${ORIGIN}/`])
    expect(feed.items).toEqual([{
      id: item.id, url: 'https://bob.example/c/c-17',
      content_html: `${LINE}<p>Agreed, but discovery is <strong>hard</strong>.</p>`,
      date_published: item._inbox.postDate, authors: [{ name: 'Bob' }],
      _source: {
        about: SOURCE_SPEC, inReplyTo: { value: `${ORIGIN}/feed.json#p-12`, feedUrl: `${ORIGIN}/feed.json`, feedTitle: 'Notes' },
        accounts: { socialspec: '@bob.example' }, comments: { count: 0, total: 0 },
      },
    }])
    expect(post()._source.comments).toEqual({ feedUrl: `${ORIGIN}/feed/comments/0.json`, count: 1, total: 1 })
    expect(post().date_modified).toBeUndefined()
    expect((await action(item.id, 'approve')).status).toBe(404)

    // The second, approved on the fallback page, comes first.
    t.now += 60_000
    await comment('c-18', '<p>Me too.</p>')
    const second = inbox(files).items[0]
    const link = /href="([^"]+)">Publish Comment</.exec(second.content_html)![1]!.replace(/&amp;/g, '&')
    const html = await (await dismissPage(new Request(link), r, 'alice.pups.test', 'approve')).text()
    expect(html).toContain('Publish this comment?')
    expect(inbox(files).items).toHaveLength(1)
    const hidden = (name: string) => new RegExp(`name="${name}" value="([^"]+)"`).exec(html)![1]!
    const done = await dismissPage(new Request(`${ORIGIN}/pups/inbox/approve`, {
      method: 'POST', headers: { 'content-type': 'application/x-www-form-urlencoded' }, body: new URLSearchParams({ id: hidden('id'), key: hidden('key') }),
    }), r, 'alice.pups.test', 'approve')
    expect(await done.text()).toContain('The comment is published.')
    expect(ids(stored('/feed/comments/0.json'))).toEqual([second.id, item.id])
    expect(post()._source.comments.count).toBe(2)

    // An edit waits for approval; the published version stays until then.
    t.now += 120_000
    await comment('c-17', '<p>Agreed, discovery is hard.</p>')
    const edit = inbox(files).items[0]
    expect([edit.id, edit._actions.actions[0].text]).toEqual([item.id, 'Edited comment from @bob.example.'])
    expect(stored('/feed/comments/0.json').items[1].content_html).toContain('but discovery')
    await action(edit.id, 'approve')
    const c = stored('/feed/comments/0.json').items[1]
    expect([c.content_html, c.date_published, !!c.date_modified]).toEqual([`${LINE}<p>Agreed, discovery is hard.</p>`, item._inbox.postDate, true])
    expect(post()._source.comments.count).toBe(2)

    // Sent again unchanged: nothing to approve.
    statusUrl = await comment('c-17', '<p>Agreed, discovery is hard.</p>')
    expect([inbox(files).items, (await status(statusUrl)).status]).toEqual([[], 'success'])

    // Deleted by its author: gone from the comment feed and the counts.
    web.set('https://bob.example/comments.json', feedDoc([]))
    await commentEndpoint(webmention(COMMENTS, 'https://bob.example/comments.json#c-17', `${ORIGIN}/feed.json#p-12`), r)
    await processQueue(r)
    expect(ids(stored('/feed/comments/0.json'))).toEqual([second.id])
    expect(post()._source.comments).toEqual({ feedUrl: `${ORIGIN}/feed/comments/0.json`, count: 1, total: 1 })

    // A deleted post takes its comments along.
    expect((await app.post({ id: 'p-12', _pups: { delete: true } })).status).toBe(200)
    expect(files.has('/feed/comments/0.json')).toBe(false)
  })

  it('replies to comments, as deep as the policy allows, counted up to the post', async () => {
    const { r, files, web, app, stored, post, status, comment, replyTo, action } = await setupComments({ allowDelete: true, maxDepth: 3, commentLimit: 3 })
    await app.post({ id: 'p-12', title: 'Is RSS the better social network?', content_text: 'I think so.' })
    await comment()
    const bob = inbox(files).items[0].id
    await action(bob, 'approve')
    const top = `${ORIGIN}/feed/comments/0.json`

    // Carol answers Bob: her reply goes into the comment feed of Bob's comment.
    const statusUrl = await replyTo('carol.example', `${top}#${bob}`)
    expect(inbox(files).items[0]._actions.actions[0].text).toBe('Reply from @carol.example.')
    const carol = inbox(files).items[0].id
    await action(carol, 'approve')
    const bobs = `${ORIGIN}/feed/comments/0/${bob}.json`
    expect((await status(statusUrl)).pubUrl).toBe(`${bobs}#${carol}`)
    const feed = stored(`/feed/comments/0/${bob}.json`)
    expect([feed.title, feed.feed_url, feed.home_page_url, feed._pups.inReplyTo])
      .toEqual(['Replies to a comment by Bob on “Is RSS the better social network?”', bobs, 'https://bob.example/c/c-17', `${top}#${bob}`])
    // The reply names the comment feed that holds Bob's comment, and no title, as Bob's comment has none.
    expect([feed.items[0]._source.inReplyTo, feed.items[0]._source.comments]).toEqual([{ value: `${top}#${bob}`, feedUrl: top }, { count: 0, total: 0 }])
    expect(stored('/feed/comments/0.json').items[0]._source.comments).toEqual({ feedUrl: bobs, count: 1, total: 1 })
    expect(post()._source.comments).toEqual({ feedUrl: top, count: 1, total: 2 })

    // Dave answers Carol, at the deepest level: no replies to his.
    await replyTo('dave.example', `${bobs}#${carol}`)
    const dave = inbox(files).items[0].id
    await action(dave, 'approve')
    const carols = `${ORIGIN}/feed/comments/0/${carol}.json`
    expect(stored(`/feed/comments/0/${carol}.json`).items[0]._source.comments).toBeUndefined()
    expect(stored(`/feed/comments/0/${bob}.json`).items[0]._source.comments).toEqual({ feedUrl: carols, count: 1, total: 1 })
    expect(stored('/feed/comments/0.json').items[0]._source.comments).toEqual({ feedUrl: bobs, count: 1, total: 2 })
    expect(post()._source.comments).toEqual({ feedUrl: top, count: 1, total: 3 })
    for (const [target, error] of [[`${carols}#${dave}`, 'max-depth'], [`${top}#s-unpublished`, 'target-gone']]) {
      const res = (await commentEndpoint(webmention(COMMENTS, 'https://erin.example/comments.json#r-1', target!), r))!
      expect([res.status, (await res.json()).error]).toEqual([400, error])
    }

    // The comment limit counts all levels.
    await replyTo('erin.example', `${ORIGIN}/feed.json#p-12`)
    const erin = inbox(files).items[0].id
    expect((await (await action(erin, 'approve')).json()).message).toBe('The post has 3 comments, as many as the feed allows.')

    // Bob deletes his comment: the replies go with it.
    web.set('https://bob.example/comments.json', feedDoc([]))
    await commentEndpoint(webmention(COMMENTS, 'https://bob.example/comments.json#c-17', `${ORIGIN}/feed.json#p-12`), r)
    await processQueue(r)
    expect(['/feed/comments/0.json', `/feed/comments/0/${bob}.json`, `/feed/comments/0/${carol}.json`].filter(p => files.has(p))).toEqual([])
    expect(post()._source.comments).toEqual({ count: 0, total: 0 })
    expect((await action(erin, 'approve')).status).toBe(200)

    // A deleted post takes the whole thread along.
    await replyTo('carol.example', `${top}#${erin}`, 'r-2')
    await action(inbox(files).items[0].id, 'approve')
    expect(files.has(`/feed/comments/0/${erin}.json`)).toBe(true)
    await app.post({ id: 'p-12', _pups: { delete: true } })
    expect([...files.keys()].filter(p => p.startsWith('/feed/comments/'))).toEqual([])
  })

  it('shows and publishes a comment without the action fallbacks of the system it comes from', async () => {
    const { files, app, stored, comment, action } = await setupComments()
    await app.post({ id: 'p-12', content_text: 'I think so.' })
    await comment('c-17', '<p>Agreed.</p><p class="without-extension-actions"><a href="https://bob.example/moderate/c-17">Moderate this comment</a></p>')
    const item = inbox(files).items[0]
    expect(item.content_html).not.toContain('bob.example/moderate')
    expect(item.content_html.startsWith('<p>Agreed.</p><p class="without-extension-actions">')).toBe(true)
    await action(item.id, 'approve')
    expect(stored('/feed/comments/0.json').items[0].content_html).toBe(`${LINE}<p>Agreed.</p>`)
  })

  it('removes the "In reply to …" line of a submission (RFC-1 fallback HTML), and starts the published comment with its own', async () => {
    const { files, app, stored, comment, action } = await setupComments()
    await app.post({ id: 'p-12', content_text: 'I think so.' })
    await comment('c-17', `<p class="without-extension-source-inreplyto">In reply to <a href="${ORIGIN}/feed.json#p-12">Alice</a></p><p>Agreed.</p>`)
    const item = inbox(files).items[0]
    expect(item.content_html).not.toContain('In reply to')
    expect(item.content_html.startsWith('<p>Agreed.</p><p class="without-extension-actions">')).toBe(true)
    await action(item.id, 'approve')
    const published = stored('/feed/comments/0.json').items[0]
    expect(published.content_html).toBe(`${LINE}<p>Agreed.</p>`)
    expect(published._source.inReplyTo.value ?? published._source.inReplyTo).toBe(`${ORIGIN}/feed.json#p-12`)
  })

  it('takes inReplyTo in the object form, and names its own feed and title, or the answered comment\'s, in the comment it publishes', async () => {
    const { files, web, app, stored, r, action, replyTo } = await setupComments({ title: 'allowed' })
    await app.post({ id: 'p-12', content_text: 'I think so.' })
    const target = `${ORIGIN}/feed.json#p-12`
    web.set('https://bob.example/comments.json', feedDoc([{
      id: 'c-17', title: 'Agreed', authors: [{ name: 'Bob' }], content_html: '<p>Agreed.</p>',
      _source: { accounts: { socialspec: '@bob.example' }, inReplyTo: { value: target, feedUrl: `${ORIGIN}/feed.json`, feedTitle: 'Not the title' } },
    }]))
    const res = (await commentEndpoint(webmention(COMMENTS, 'https://bob.example/comments.json#c-17', target), r))!
    expect(res.status).toBe(201)
    await processQueue(r)
    const item = inbox(files).items[0]
    expect(item._inbox.target).toBe(target)
    await action(item.id, 'approve')
    expect(stored('/feed/comments/0.json').items[0]._source.inReplyTo).toEqual({ value: target, feedUrl: `${ORIGIN}/feed.json`, feedTitle: 'Notes' })
    // A reply to a comment with a title takes the comment's title.
    const top = `${ORIGIN}/feed/comments/0.json`
    await replyTo('carol.example', `${top}#${item.id}`)
    await action(inbox(files).items[0].id, 'approve')
    expect(stored(`/feed/comments/0/${item.id}.json`).items[0]._source.inReplyTo).toEqual({ value: `${top}#${item.id}`, feedUrl: top, feedTitle: 'Agreed' })
  })

  it("the owner's own comments are published at once, never in the inbox", async () => {
    const { r, files, app, stored, post, status, comment, action } = await setupComments({ allowEdit: true })
    await app.post({ id: 'p-12', content_text: 'A post' })
    await comment()
    const bob = inbox(files).items[0].id
    await action(bob, 'approve')
    /** Alice's comment in a feed on her own server, submitted and processed. Returns its status. */
    const mine = async (html: string, target: string) => {
      files.set('/feed/mine.json', JSON.stringify(ownFeed([{ id: 'a-1', url: `${ORIGIN}/a-1`, content_html: html, authors: [{ name: 'Alice' }], _source: { inReplyTo: target } }])))
      const res = (await commentEndpoint(webmention(COMMENTS, `${ORIGIN}/feed/mine.json#a-1`, target), r))!
      expect(res.status, await res.clone().text()).toBe(201)
      await processQueue(r)
      return status(res.headers.get('location')!)
    }
    const s = await mine('<p>Thanks, Bob!</p>', `${ORIGIN}/feed/comments/0.json#${bob}`)
    expect([inbox(files).items, s.status, s.pubUrl]).toEqual([[], 'success', `${ORIGIN}/feed/comments/0/${bob}.json#${s.guid}`])
    const reply = stored(`/feed/comments/0/${bob}.json`).items[0]
    // A reply to a comment without a title: the line names the comment's link, and links to it.
    expect([reply.content_html, reply.authors]).toEqual([
      `${BOB_LINE}<p>Thanks, Bob!</p>`,
      [{ name: 'Alice' }]])
    expect(post()._source.comments.total).toBe(2)

    // An edit is published at once, too.
    await mine('<p>Thanks a lot, Bob!</p>', `${ORIGIN}/feed/comments/0.json#${bob}`)
    expect([inbox(files).items, stored(`/feed/comments/0/${bob}.json`).items[0].content_html]).toEqual([[], `${BOB_LINE}<p>Thanks a lot, Bob!</p>`])

    // A feed that only delivers comments: nothing to publish, and nothing for the inbox.
    const u = await setupComments({}, 'no')
    await u.app.post({ id: 'p-12', content_text: 'A post' })
    u.files.set('/feed/mine.json', JSON.stringify(ownFeed([{ id: 'a-1', content_html: '<p>My own words.</p>', _source: { inReplyTo: `${ORIGIN}/feed.json#p-12` } }])))
    const res = (await commentEndpoint(webmention(COMMENTS, `${ORIGIN}/feed/mine.json#a-1`, `${ORIGIN}/feed.json#p-12`), u.r))!
    await processQueue(u.r)
    expect([u.files.has('/pups/private/inbox.json') ? inbox(u.files).items : [], (await u.status(res.headers.get('location')!)).status]).toEqual([[], 'success'])
  })

  it('Dismiss rejects; the comment limit; feeds that only deliver comments', async () => {
    const { files, app, status, comment, action } = await setupComments({ commentLimit: 1 })
    await app.post({ id: 'p-12', content_text: 'A post' })
    const statusUrl = await comment()
    await action(inbox(files).items[0].id, 'dismiss')
    expect(await status(statusUrl)).toMatchObject({ status: 'failure', code: 'moderation-rejected' })
    expect(files.has('/feed/comments/0.json')).toBe(false)

    await comment('c-18')
    await comment('c-19')
    const [b, a] = inbox(files).items
    expect((await action(a.id, 'approve')).status).toBe(200)
    const res = await action(b.id, 'approve')
    expect([res.status, (await res.json()).message]).toEqual([409, 'The post has 1 comments, as many as the feed allows.'])
    expect(inbox(files).items.map((i: any) => i.id)).toEqual([b.id])

    // republish: no: the owner only reads the comments.
    const u = await setupComments({}, 'no')
    await u.app.post({ id: 'p-12', content_text: 'A post' })
    const s = await u.comment()
    expect(inbox(u.files).items[0]._actions.actions.map((x: any) => x.template).filter(Boolean)).toEqual(['dismiss'])
    expect((await u.status(s)).status).toBe('success')
    expect((await u.action(inbox(u.files).items[0].id, 'approve')).status).toBe(409)
  })

  it('republish summary publishes an abstract, linked to the full text', async () => {
    const { files, app, stored, status, comment, action, web, r } = await setupComments({ maxLength: 1000 }, 'summary')
    await app.post({ id: 'p-12', content_text: 'A post' })
    await comment('c-17', `<p>${'Feeds are <strong>great</strong>, '.repeat(12)}really.</p>`)
    const item = inbox(files).items[0]
    expect(item._pups).toEqual({ republish: 'summary' })
    expect(item.content_html).toContain('<strong>great</strong>')
    await action(item.id, 'approve')
    const c = stored('/feed/comments/0.json').items[0]
    expect(c.content_html).toBeUndefined()
    expect([[...c.content_text].length, c.content_text.at(-1), c.url]).toEqual([150, '…', 'https://bob.example/c/c-17'])
    expect(c.content_text.startsWith('Feeds are great, Feeds are great,')).toBe(true)

    // Without a link to the full text, the comment is refused.
    web.set('https://bob.example/comments.json', feedDoc([{ id: 'c-18', content_text: 'No link', _source: { inReplyTo: `${ORIGIN}/feed.json#p-12` } }]))
    const res = (await commentEndpoint(webmention(COMMENTS, 'https://bob.example/comments.json#c-18', `${ORIGIN}/feed.json#p-12`), r))!
    await processQueue(r)
    expect((await status(res.headers.get('location')!)).code).toBe('link-missing')

    // Submitted for full republishing, approved after the feed changed to summary: an abstract.
    const u = await setupComments()
    await u.app.post({ id: 'p-12', content_text: 'A post' })
    await u.comment()
    await u.app.put({ ...u.stored('/feed.json'), _submissions: submissions({}, 'summary') })
    await u.action(inbox(u.files).items[0].id, 'approve')
    expect(u.stored('/feed/comments/0.json').items[0].content_text).toBe('Agreed, but discovery is hard.')

    // And when it no longer publishes comments at all, nothing is published.
    await u.comment('c-18')
    await u.app.put({ ...u.stored('/feed.json'), _submissions: submissions({}, 'no') })
    const no = await u.action(inbox(u.files).items[0].id, 'approve')
    expect([no.status, (await no.json()).message]).toEqual([409, "The feed doesn't publish comments anymore."])
  })
})
