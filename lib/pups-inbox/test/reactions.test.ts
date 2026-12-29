import { describe, expect, it } from 'vitest'
import { commentEndpoint, matchReaction, processQueue, reactionList, submissionKind } from '../src'
import { setupComments, submissions } from './comments-setup'
import { COMMENTS, feedDoc, inbox, ORIGIN, testReceiver, webmention } from './helpers'

// Reactions: one-emoji submissions to a kept feed, counted in the items' _reactions.
const POST = `${ORIGIN}/feed.json#p-12`
const RECORD = '/pups/private/reactions/feed/0.json'

/** A receiver whose main feed takes 👍 ❤️ 😂 besides comments, with the post p-12. */
async function setup(policy: Record<string, unknown> = {}, reactions: unknown = '👍❤️😂') {
  const t = await setupComments(policy)
  const { app, stored, web, r } = t
  await app.put({ ...stored('/feed.json'), _submissions: { ...submissions(policy), policies: { ...submissions(policy).policies, reactions } } })
  await app.post({ id: 'p-12', title: 'Is RSS the better social network?', content_text: 'I think so.' })
  /** An item by `host` with `content`, in reply to `target`, submitted and processed. Returns the status. */
  const react = async (host: string, content: string, target = POST, id = 'x-1', extra: Record<string, unknown> = {}) => {
    const feed = `https://${host}/comments.json`
    web.set(feed, feedDoc([{ id, content_text: content, _source: { accounts: { socialspec: `@${host}` }, inReplyTo: target }, ...extra }]))
    const res = (await commentEndpoint(webmention(COMMENTS, `${feed}#${id}`, target), r))!
    expect(res.status, await res.clone().text()).toBe(201)
    await processQueue(r)
    const { guid: _, ...status } = await t.status(res.headers.get('location')!)
    return status
  }
  return { ...t, react }
}

describe('reactions', () => {
  it('are the grapheme clusters of the policy, compared without variation selectors and skin tones', () => {
    expect(reactionList('👍❤️😂😮')).toEqual(['👍', '❤️', '😂', '😮'])
    expect(reactionList(' 👍 👍🏽 ❤ ❤️ 👨‍👩‍👧 ')).toEqual(['👍', '❤', '👨‍👩‍👧'])
    expect([reactionList(''), reactionList(['👍']), reactionList(undefined), reactionList('x'.repeat(30))]).toEqual([[], [], [], ['x']])
    expect([matchReaction('👍🏽', ['👍']), matchReaction('❤', ['👍', '❤️']), matchReaction('😮', ['👍'])]).toEqual(['👍', '❤️', undefined])
    const kind = (post: Record<string, string>) => submissionKind(post)
    expect([kind({ text: '' }), kind({ text: '👍' }), kind({ html: '<p><strong>👨‍👩‍👧</strong></p>' }), kind({ markdown: 'ok' })])
      .toEqual([{ kind: 'removal' }, { kind: 'reaction', text: '👍' }, { kind: 'reaction', text: '👨‍👩‍👧' }, { kind: 'comment' }])
    // A comment that is only an image is a removal; HTML that Comment HTML refuses is a comment, whose check says why.
    expect([kind({ html: '<p><img src="https://x.example/a.png" alt=""></p>' }), kind({ html: '<p>👍' })]).toEqual([{ kind: 'removal' }, { kind: 'comment' }])
  })

  it('are counted per account, changed and removed, and never reach the inbox', async () => {
    const { files, post, stored, react } = await setup()
    expect(await react('bob.example', '👍')).toEqual({ status: 'success', reaction: '👍' })
    expect(post()._reactions).toEqual({ '👍': 1 })
    expect(inbox(files)?.items ?? []).toEqual([])
    // ❤ is ❤️, counted as the policy spells it, in the policy's order.
    expect(await react('carol.example', '❤', POST, 'c-9')).toEqual({ status: 'success', reaction: '❤️' })
    expect(await react('dave.example', '👍🏽')).toEqual({ status: 'success', reaction: '👍' })
    expect(Object.entries(post()._reactions)).toEqual([['👍', 2], ['❤️', 1]])
    expect(stored('/feed/feed.000000.json').items[0]._reactions).toEqual(post()._reactions)
    // Who reacted is only in the private record, never in a feed.
    expect(stored(RECORD).post).toEqual({
      'bob.example': { reaction: '👍', source: 'https://bob.example/comments.json#x-1' },
      'carol.example': { reaction: '❤️', source: 'https://carol.example/comments.json#c-9' },
      'dave.example': { reaction: '👍', source: 'https://dave.example/comments.json#x-1' },
    })
    expect(post()._source.comments).toEqual({ count: 0, total: 0 })

    // Another item of the same account replaces its reaction; an empty one removes it.
    expect(await react('bob.example', '😂', POST, 'x-2')).toEqual({ status: 'success', reaction: '😂' })
    expect(post()._reactions).toEqual({ '👍': 1, '❤️': 1, '😂': 1 })
    expect(await react('bob.example', '', POST, 'x-3')).toEqual({ status: 'deleted' })
    expect(await react('bob.example', '', POST, 'x-3')).toEqual({ status: 'deleted' })
    expect(post()._reactions).toEqual({ '👍': 1, '❤️': 1 })
  })

  it('a deleted item removes its reaction only while it is the current one', async () => {
    const { web, r, post, files, react } = await setup()
    await react('carol.example', '❤️', POST, 'c-1')
    await react('carol.example', '😂', POST, 'c-2')
    const resend = async (id: string) => {
      web.set('https://carol.example/comments.json', feedDoc([]))
      await commentEndpoint(webmention(COMMENTS, `https://carol.example/comments.json#${id}`, POST), r)
      await processQueue(r)
    }
    await resend('c-1')
    expect(post()._reactions).toEqual({ '😂': 1 })
    await resend('c-2')
    expect([post()._reactions, files.has(RECORD)]).toEqual([undefined, false])
  })

  it('are refused unless allowed and given by an account on the host of the author feed', async () => {
    const { post, react } = await setup()
    expect(await react('bob.example', '😮')).toEqual({ status: 'failure', code: 'reaction-not-allowed', text: 'The reactions here are 👍 ❤️ 😂.' })
    // One character is never a comment in a feed with reactions, whatever minLength says.
    expect((await react('bob.example', 'x')).code).toBe('reaction-not-allowed')
    expect((await react('bob.example', '👍', POST, 'x-1', { _source: { inReplyTo: POST } })).code).toBe('socialspec-missing')
    expect((await react('bob.example', '👍', POST, 'x-1', { _source: { accounts: { socialspec: '@eve.example' }, inReplyTo: POST } })).code).toBe('socialspec-mismatch')
    expect((await react('bob.example', '👍', POST, 'x-1', { _source: { accounts: { socialspec: '@bob.example' }, inReplyTo: `${ORIGIN}/feed.json#p-13` } })).code)
      .toBe('in-reply-to-mismatch')
    expect(post()._reactions).toBeUndefined()
  })

  it('leave longer submissions to the comments policy, with a minLength of at least 2', async () => {
    const { files, react } = await setup({ minLength: 1 })
    expect(await react('bob.example', 'ok')).toEqual({ status: 'pending' })
    expect(inbox(files).items.map((i: any) => i._inbox.type)).toEqual(['submission'])
    // The comment that waits is replaced when its item becomes a reaction.
    expect(await react('bob.example', '👍')).toEqual({ status: 'success', reaction: '👍' })
    expect(inbox(files).items).toEqual([])
  })

  it('to published comments are counted on the comment, and go with it', async () => {
    const { r, web, files, post, stored, comment, action, react } = await setup({ allowEdit: true, allowDelete: true })
    await comment()
    const id = inbox(files).items[0].id
    await action(id, 'approve')
    const target = `${ORIGIN}/feed/comments/0.json#${id}`
    expect(await react('carol.example', '😂', target)).toEqual({ status: 'success', reaction: '😂' })
    expect(stored('/feed/comments/0.json').items[0]._reactions).toEqual({ '😂': 1 })
    expect(post()._reactions).toBeUndefined()
    expect(stored(RECORD)).toEqual({
      about: 'https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md#reactions',
      comments: { [id]: { 'carol.example': { reaction: '😂', source: 'https://carol.example/comments.json#x-1' } } },
    })

    // An approved edit keeps them.
    await comment('c-17', '<p>Agreed, discovery is hard.</p>')
    await action(id, 'approve')
    expect(stored('/feed/comments/0.json').items[0]).toMatchObject({ content_html: expect.stringContaining('discovery is hard.'), _reactions: { '😂': 1 } })

    // Bob deletes the comment: its reactions go too, the post's stay.
    await react('dave.example', '👍')
    web.set('https://bob.example/comments.json', feedDoc([]))
    await commentEndpoint(webmention(COMMENTS, 'https://bob.example/comments.json#c-17', POST), r)
    await processQueue(r)
    expect(files.has('/feed/comments/0.json')).toBe(false)
    expect(stored(RECORD)).toEqual({
      about: 'https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md#reactions',
      post: { 'dave.example': { reaction: '👍', source: 'https://dave.example/comments.json#x-1' } },
    })
  })

  it('apps can\'t set _reactions, edits keep them, and deleting a post deletes its record', async () => {
    const { app, post, files, react } = await setup()
    await app.post({ id: 'p-20', content_text: 'New', _reactions: { '👍': 99 } })
    expect(post('p-20')._reactions).toBeUndefined()
    await react('bob.example', '👍')
    await app.post({ id: 'p-12', _archive: { index: 0 }, title: 'Changed', content_text: 'I still think so.', _reactions: { '😂': 5 } })
    expect([post().title, post()._reactions]).toEqual(['Changed', { '👍': 1 }])
    expect(files.has(RECORD)).toBe(true)
    await app.post({ id: 'p-12', _archive: { index: 0 }, _pups: { delete: true } })
    expect([post(), files.has(RECORD)]).toEqual([undefined, false])
  })

  it('in a feed without comments, and not on closed posts', async () => {
    const { app, stored, post, r, react } = await setup()
    const s = stored('/feed.json')._submissions
    await app.put({ ...stored('/feed.json'), _submissions: { ...s, policies: { reactions: '👍' } } })
    expect(await react('bob.example', '👍')).toEqual({ status: 'success', reaction: '👍' })
    expect(await react('bob.example', 'A comment', POST, 'x-2')).toEqual({ status: 'failure', code: 'comments-disabled', text: 'This feed accepts reactions, but no comments.' })
    expect(post()._reactions).toEqual({ '👍': 1 })
    await app.post({ id: 'p-30', content_text: 'Closed', _commenting: { allowComments: false } })
    const res = (await commentEndpoint(webmention(COMMENTS, 'https://bob.example/comments.json#x-9', `${ORIGIN}/feed.json#p-30`), r))!
    expect([res.status, (await res.json()).error]).toEqual([400, 'comments-disabled'])
  })

  it('only where the server writes the items: elsewhere a one-emoji comment is a comment', async () => {
    const { r, files, web } = await testReceiver()
    files.set('/notes.json', JSON.stringify({
      version: 'https://jsonfeed.org/version/1.1', title: 'Notes', items: [{ id: 'n-1', content_text: 'Hi' }],
      _submissions: { url: COMMENTS, republish: 'no', policies: { comments: { minLength: 1 }, reactions: '👍' } },
    }))
    web.set('https://bob.example/c.json', feedDoc([{ id: 'x', content_text: '👍', _source: { accounts: { socialspec: '@bob.example' }, inReplyTo: `${ORIGIN}/notes.json#n-1` } }]))
    const res = (await commentEndpoint(webmention(COMMENTS, 'https://bob.example/c.json#x', `${ORIGIN}/notes.json#n-1`), r))!
    await processQueue(r)
    expect(res.status).toBe(201)
    expect(inbox(files).items.map((i: any) => i.content_html)).toEqual([expect.stringContaining('<p>👍</p>')])
  })
})
