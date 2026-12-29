import { putKeptFeed } from 'pups-feeds'
import { describe, expect, it } from 'vitest'
import { commentEndpoint, decryptedBody, FetchError, type ModerationStore, processQueue, saveModeration } from '../src'
import { setupComments, submissions } from './comments-setup'
import { COMMENTS, feedDoc, inbox, jsonFeed, ORIGIN } from './helpers'

// Encrypted submissions, and the comments of members on restricted feeds (Restricted Feeds `autoApprove`). The PHP
// tests are pups-php/tests/encrypted_test.php.
const FAMILY = `${ORIGIN}/feed/family.json`
const TARGET = `${FAMILY}#first`
const SECRET = 'https://bob.example/enc/x.json'
const MEMBERS = ['bob.example', 'carol.example']

const b64url = (b: ArrayBuffer | Uint8Array) => btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
const bytes = (s: string) => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/')), c => c.charCodeAt(0))
const newKey = () => b64url(crypto.getRandomValues(new Uint8Array(32)))

/** Encrypts `text` as Encrypted Submissions says, with a header that `header` changes. */
async function encrypt(text: string, key: string, header: object = {}, tagLength = 16) {
  const prot = b64url(new TextEncoder().encode(JSON.stringify({ alg: 'dir', enc: 'A256GCM', cty: 'application/feed+json', ...header })))
  const iv = crypto.getRandomValues(new Uint8Array(12))
  const k = await crypto.subtle.importKey('raw', bytes(key), 'AES-GCM', false, ['encrypt'])
  const out = new Uint8Array(await crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData: new TextEncoder().encode(prot), tagLength: tagLength * 8 }, k, new TextEncoder().encode(text)))
  return JSON.stringify({ protected: prot, iv: b64url(iv), ciphertext: b64url(out.slice(0, -tagLength)), tag: b64url(out.slice(-tagLength)) })
}

const secretItem = (content_html: string, extra: object = {}, inReplyTo = TARGET) =>
  ({ id: 'c-1', authors: [{ name: 'Bob' }], content_html, _source: { accounts: { socialspec: '@bob.example' }, inReplyTo }, ...extra })

/** A server with a restricted feed, a log, and a model that rates every comment as `safe`. */
async function setupFamily(policy: Record<string, unknown> = {}, safe = 0.99) {
  const t = await setupComments()
  const { r, files, web, status, host } = t
  host.encryption = ['A256GCM']
  const logs: string[] = []
  r.log = (event, data) => void logs.push(`${event} ${JSON.stringify(data)}`)
  let settings: string | undefined, rated = 0
  const moderation: ModerationStore = r.moderation = {
    load: async () => settings, save: async json => void (settings = json), tokens: async () => 0, addTokens: async () => {},
    fetch: async () => (rated++, Response.json({ choices: [{ message: { content: JSON.stringify({ safe }) } }] })),
  }
  const moderate = (...on: string[]) => saveModeration(moderation, new URLSearchParams(on.map(k => [`moderation_${k}`, k == 'key' ? 'sk-1' : '1'])))
  const put = async (extra: object = {}, path = '/feed/family.json') => {
    const c = await putKeptFeed(host, path, JSON.stringify({
      version: 'https://jsonfeed.org/version/1.1', title: 'Family', items: [{ id: 'first', content_text: 'Hello family' }], _pups: { pupsControlled: true },
      _access: { level: 'restricted', domains: MEMBERS }, _submissions: submissions(policy), ...extra,
    }), files.get(path))
    c.files.forEach(f => files.set(f.path, f.text))
    c.deletes.forEach(p => files.delete(p))
  }
  await put()
  /** Bob's comment feed, encrypted with a new key and served. Returns the key. */
  const serve = async (items: unknown[], extra: Record<string, unknown> = {}) => {
    const key = newKey()
    web.set(SECRET, { ...feedDoc([]), body: await encrypt(jsonFeed(items, extra) + '    ', key) })
    return key
  }
  const submit = async (fields: Record<string, string> | [string, string][]) => (await commentEndpoint(new Request(COMMENTS, { method: 'POST', body: new URLSearchParams(fields) }), r))!
  /** Sends the webmention with a key, or without one, and returns the status after the queue was worked through. */
  const send = async (key?: string, source = SECRET, target = TARGET) => {
    const res = await submit({ source: `${source}#c-1`, target, ...key && { source_key: key } })
    expect(res.status, await res.clone().text()).toBe(201)
    await processQueue(r)
    return status(res.headers.get('location')!)
  }
  const comments = (): any[] => files.has('/feed/family/comments/0.json') ? t.stored('/feed/family/comments/0.json').items : []
  return { ...t, logs, moderate, put, serve, submit, send, comments, rated: () => rated }
}

describe('encrypted submissions', () => {
  it('decrypts the test vector of Encrypted Submissions, and nothing that is not valid', async () => {
    const key = 'AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8'
    const jwe = {
      protected: 'eyJhbGciOiJkaXIiLCJlbmMiOiJBMjU2R0NNIiwiY3R5IjoiYXBwbGljYXRpb24vZmVlZCtqc29uIn0', iv: 'ICEiIyQlJicoKSor',
      ciphertext: 'qRjQFR7rc2F0XnjsqWyAiaNzw7Pt8wyACpMJdmflLG5a-IB2_UxatDvMQKN6JT28i16A67gGDyKhDxJ4IsYo8fpPuW775Mes0BHLTt9_A0O2ugImm9nlcaE7p0RuQ-q5eiAMbOq0AWJEvogl_IWiZgLy6mCrpY1kPqBif5n-1kce3l_2T5pzwl-gjR5nUjLDr6tGRb_99OlfZZJJ77a14r-UUUawilnmktinn9YHKonWzuH5aePvHUvgzoTGGvOKw4NWNlSm5H91PZWez_OL7O0F1T7m_zO_IZ8pfGd0ay0cNE6rvU9f3HNE-7HJ1rAx6l-SqRMqJROeHyFVK1RY1g',
      tag: 'u_LI2yVi64Vq3pq9xne1vg',
    }
    const failure = (body: unknown, k: string | undefined = key) => decryptedBody(SECRET, typeof body == 'string' ? body : JSON.stringify(body), k)
      .then(() => undefined, e => (e as FetchError).failure)
    const text = await decryptedBody(SECRET, JSON.stringify(jwe), key)
    expect([new TextEncoder().encode(text).length, JSON.parse(text).items[0].content_text]).toEqual([256, '👍'])
    for (const k of ['iv', 'ciphertext', 'tag'] as const) expect(await failure({ ...jwe, [k]: 'B' + jwe[k].slice(1) }), k).toBe('decryption-failed')
    expect(await failure({ ...jwe, tag: b64url(bytes(jwe.tag).slice(0, 4)) })).toBe('decryption-failed')
    expect(await failure(await encrypt('{}', key, {}, 12))).toBe('decryption-failed')
    // Moving bytes between the ciphertext and the tag must not help.
    expect(await failure({ ...jwe, ciphertext: jwe.ciphertext.slice(0, -4), tag: jwe.ciphertext.slice(-4) + jwe.tag })).toBe('decryption-failed')
    expect(await failure(jwe, newKey())).toBe('decryption-failed')
    expect(await failure(jsonFeed([]))).toBe('decryption-failed')
    expect(await decryptedBody(SECRET, JSON.stringify(jwe)).catch(e => e.failure)).toBe('source-key-missing')
    expect(await decryptedBody(SECRET, jsonFeed([]))).toBe(jsonFeed([]))
    for (const header of [{ zip: 'DEF' }, { crit: ['exp'] }, { alg: 'A256KW' }, { enc: 'A128GCM' }])
      expect(await failure(await encrypt('{}', key, header)), JSON.stringify(header)).toBe('encryption-unsupported')
    for (const extra of [{ recipients: [] }, { encrypted_key: 'x' }, { header: { a: 1 } }, { unprotected: { a: 1 } }])
      expect(await failure({ ...jwe, ...extra }), JSON.stringify(extra)).toBe('encryption-unsupported')
  })

  it('publishes a member\'s comment, its edit and its deletion; nothing links to its source', async () => {
    const { serve, send, comments, files } = await setupFamily({ allowEdit: true, allowDelete: true })
    expect((await send(await serve([secretItem('<p>Our secret</p>')]))).status).toBe('success')
    expect([comments()[0].content_html, comments()[0]._source.accounts.socialspec]).toEqual(['<p>Our secret</p>', '@bob.example'])
    expect(JSON.stringify(comments())).not.toContain(SECRET)
    const [item] = inbox(files).items
    expect([item._inbox.source, item._actions.actions[0]]).toEqual([`${SECRET}#c-1`, { type: 'display', text: 'Comment from @bob.example.', group: 'origin' }])
    expect(item.content_html).not.toContain(SECRET)

    // Anybody can send a webmention without the key or with a wrong one: it changes nothing.
    expect([(await send()).code, (await send(newKey())).code]).toEqual(['source-key-missing', 'decryption-failed'])
    expect(comments()[0].content_html).toBe('<p>Our secret</p>')

    const old = comments()[0].date_published
    expect((await send(await serve([secretItem('<p>Our new secret</p>')]))).status).toBe('success')
    expect(comments().map(i => [i.content_html, i.date_published])).toEqual([['<p>Our new secret</p>', old]])
    expect((await send(await serve([]))).status).toBe('deleted')
    expect(comments()).toEqual([])
  })

  it('takes them only for the target they name, from members, with one item per file and no further pages', async () => {
    const { serve, send, submit, web, fetched, r, status } = await setupFamily()
    expect((await send(await serve([secretItem('<p>Hi there</p>', {}, `${FAMILY}#other`)]))).code).toBe('in-reply-to-mismatch')
    expect((await send(await serve([secretItem('<p>Hi there</p>'), secretItem('<p>Two</p>', { id: 'c-2' })]))).code).toBe('ambiguous-source')
    await send(await serve([], { next_url: 'https://bob.example/enc/2.json' }))
    expect(fetched).not.toContain('https://bob.example/enc/2.json')
    const key = await serve([secretItem('<p>Hi there</p>')])
    web.set('https://mallory.example/x.json', web.get(SECRET)!)
    expect((await send(key, 'https://mallory.example/x.json')).code).toBe('restricted')
    const fields = { source: `${SECRET}#c-1`, target: TARGET }
    for (const bad of ['short', `${key}=`, key.slice(0, 42), `+${key.slice(1)}`, '']) expect((await submit({ ...fields, source_key: bad })).status, bad).toBe(400)
    expect((await submit([...Object.entries(fields), ['source_key', key], ['source_key', key]])).status).toBe(400)
    const json = (source_key: unknown) => commentEndpoint(new Request(COMMENTS, {
      method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ ...fields, source_key }),
    }), r)
    expect([(await json([key]))!.status, (await json(7))!.status]).toEqual([400, 400])
    const res = await json(key)
    await processQueue(r)
    expect((await status(res!.headers.get('location')!)).status).toBe('success')
    // The key is in the webmention: without HTTPS, nobody could keep it secret.
    r.base = 'http://alice.pups.test'
    expect(await (await json(key))!.json()).toMatchObject({ error: 'encryption-unsupported' })
  })

  it('keeps the first webmention if one with a wrong key follows, and the key secret', async () => {
    const { serve, send, submit, comments, jobs, logs, r } = await setupFamily()
    const fields = { source: `${SECRET}#c-1`, target: TARGET }
    let key = await serve([secretItem('<p>Nobody knows</p>')])
    for (const k of [key, undefined, newKey()]) expect((await submit({ ...fields, ...k && { source_key: k } })).status).toBe(201)
    expect(jobs.size).toBe(3)
    await processQueue(r)
    expect([comments()[0].content_html, jobs.size]).toEqual(['<p>Nobody knows</p>', 0])
    expect(logs.join('\n')).not.toMatch(new RegExp(`${key}|Nobody knows`))

    // The status page quotes nothing.
    const s = await send(await serve([secretItem('<p><a href="javascript:mysecret">x</a> <mysecret>y</mysecret></p>')]))
    expect(s.status).toBe('failure')
    expect(JSON.stringify(s) + logs).not.toContain('mysecret')

    // A job that keeps crashing is dropped, and logged without its key.
    key = await serve([secretItem('<p>Hi there</p>')])
    await submit({ ...fields, source_key: key })
    for (const [k, job] of jobs) jobs.set(k, { ...job, attempts: 3 })
    await processQueue(r)
    expect([jobs.size, logs.some(l => l.startsWith('mention.dropped'))]).toEqual([0, true])
    expect(logs.join('\n')).not.toContain(key)
  })

  it('lets the model rate them only if the owner allows it', async () => {
    const { put, serve, send, moderate, rated, action, files } = await setupFamily()
    await put({ _access: { level: 'restricted', domains: MEMBERS, autoApprove: false } })
    await moderate('enabled', 'key')
    const secret = async () => (await send(await serve([secretItem('<p>Hi there</p>')]))).status
    expect([await secret(), rated()]).toEqual(['pending', 0])
    await moderate('enabled', 'encrypted')
    await action(inbox(files).items[0].id, 'dismiss')
    expect([await secret(), rated()]).toEqual(['success', 1])
  })
})

describe('comments on restricted feeds', () => {
  it('are published at once for members, unless the feed asks for approval', async () => {
    const { put, moderate, replyTo, status, rated, files, comments, action } = await setupFamily({}, 0.1)
    await moderate('enabled', 'notify', 'key')
    expect((await status(await replyTo('bob.example', TARGET))).status).toBe('success')
    expect(rated()).toBe(0)
    const [item] = inbox(files).items
    expect([item._inbox.type, item._actions.actions.map((a: any) => a.template), item._pups.moderation]).toEqual(['reply', [undefined, undefined, 'reject', 'dismiss'], undefined])
    expect(item.content_html).toContain('Published at once, as a comment by a member of the feed.')
    expect((await action(item.id, 'reject')).status).toBe(200)
    expect(comments()).toEqual([])
    // Without the notifications, it doesn't get into the inbox.
    await moderate()
    expect((await status(await replyTo('carol.example', TARGET))).status).toBe('success')
    expect(inbox(files).items).toEqual([])

    await put({ _access: { level: 'restricted', domains: MEMBERS, autoApprove: false } })
    expect((await status(await replyTo('bob.example', TARGET, 'r-2'))).status).toBe('pending')
    // A public feed never does it, whatever _access says.
    await put({ _access: { level: 'public', autoApprove: true } })
    expect((await status(await replyTo('mallory.example', TARGET, 'r-3'))).status).toBe('pending')
  })
})
