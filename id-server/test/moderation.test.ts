import { env } from 'cloudflare:workers'
import { afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { api, mockFetch, register, useVars, web } from './helpers'

const MODEL = 'https://openrouter.ai/api/v1/chat/completions'
/** The names the fake model was asked about, and what it got. */
const asked: string[] = []
let lastRequest: any

/**
 * A fake model: refuses texts with "porn" (adult) and "paypal" (misleading), fails for "fail", babbles for "junk". For a
 * profile it names the first refused text; `asked` gets the name, or `name|displayName|description`.
 */
function fakeModel() {
  web.set(MODEL, async req => {
    lastRequest = await req.json()
    const input = JSON.parse(lastRequest.messages[1].content)
    const texts: [string, string][] = Object.entries(input)
    asked.push(texts.map(([, t]) => t).join('|'))
    const all = texts.map(([, t]) => t).join(' ')
    if (all.includes('fail')) return Response.json({ error: { message: 'overloaded' } }, { status: 503 })
    const field = texts.find(([, t]) => /porn|paypal/i.test(t))?.[0]
    const verdict = !field ? { allowed: true, field: 'name', category: 'none', reason: 'An ordinary name.' }
      : /porn/i.test(input[field]) ? { allowed: false, field, category: 'adult', reason: 'Sexual.' }
      : { allowed: false, field, category: 'misleading', reason: 'Impersonates PayPal.' }
    const name = all
    const content = name.includes('junk') ? 'I think it is fine.' : `Sure: ${JSON.stringify(verdict)}`
    return Response.json({ choices: [{ message: { content } }], usage: { total_tokens: 120 } })
  })
}

const check = (name: string, userId = 'm-1') => api('GET', `/names/${name}?userId=${userId}`)
const resetCounts = () => (env as any).DIRECTORY.batch(['name_checks', 'check_log'].map(t => (env as any).DIRECTORY.prepare(`DELETE FROM ${t}`)))

beforeAll(() => {
  mockFetch()
  fakeModel()
})
beforeEach(async () => {
  useVars({ NAME_MODERATION_API_KEY: 'sk-test' })
  asked.length = 0
  await resetCounts()
})
afterEach(() => useVars())

describe('name moderation', () => {
  it('asks the model about new names, once per name', async () => {
    expect((await check('gentle-river')).body).toEqual({ name: 'gentle-river', host: 'gentle-river.downread.test', available: true })
    expect(lastRequest).toMatchObject({ model: 'openai/gpt-5.4-nano', reasoning: { effort: 'minimal' } })
    expect(lastRequest.messages[0].content).toContain('misleading')
    expect((await check('mypornpage')).body).toEqual({
      name: 'mypornpage', host: 'mypornpage.downread.test', available: false, reason: 'refused', category: 'adult', message: 'Sexual.',
    })
    expect((await check('gentle-river', 'm-2')).body.available).toBe(true)
    expect((await check('mypornpage', 'm-2')).body.reason).toBe('refused')
    expect(asked).toEqual(['gentle-river', 'mypornpage'])
    // The cheap checks come first and cost nothing.
    expect((await check('www')).body.reason).toBe('reserved')
    expect((await check('x')).body.reason).toBe('invalid')
    expect(asked).toHaveLength(2)
  })

  it('rates the whole profile in one call when registering, renaming and changing it', async () => {
    useVars({ NAME_MODERATION_API_KEY: 'sk-test', CHECKS_PER_USER: '20' })
    const r = await register('m-3', 'paypal-help')
    expect([r.status, r.body.error, r.body.category, r.body.message]).toEqual([422, 'refused_name', 'misleading', 'Impersonates PayPal.'])
    // The display name and the description are rated with the name; the refusal names the field.
    const d = await register('m-3', 'calm-lake', 'Porn Star')
    expect([d.status, d.body.error, d.body.field, d.body.category]).toEqual([422, 'refused_content', 'displayName', 'adult'])
    const e = await register('m-3', 'calm-lake', 'Tim', { description: 'Official PayPal account' })
    expect([e.body.error, e.body.field]).toEqual(['refused_content', 'description'])
    expect((await register('m-3', 'calm-lake', 'Tim')).status).toBe(201)
    expect(asked).toEqual(['paypal-help|Tim|', 'calm-lake|Porn Star|', 'calm-lake|Tim|Official PayPal account', 'calm-lake|Tim|'])
    // The refused name is known now: refused at once, also in the quick check.
    expect((await check('paypal-help', 'm-9')).body.reason).toBe('refused')
    expect(asked).toHaveLength(4)
    asked.length = 0
    const renamed = await api('POST', '/users/m-3/rename', { name: 'paypal-fan' })
    expect([renamed.status, renamed.body.error]).toEqual([422, 'refused_name'])
    const changed = await api('PATCH', '/users/m-3', { description: 'I like porn' })
    expect([changed.status, changed.body.error, changed.body.field]).toEqual([422, 'refused_content', 'description'])
    expect((await api('GET', '/users/m-3')).body.description).toBe('')
    expect((await api('PATCH', '/users/m-3', { description: 'Reads feeds.' })).status).toBe(200)
    // Unchanged texts aren't rated again.
    expect((await api('PATCH', '/users/m-3', { description: 'Reads feeds.' })).status).toBe(200)
    // A user who has an id spends nothing on registering another.
    expect((await register('m-3', 'another-name')).body.error).toBe('user_exists')
    expect(asked).toEqual(['paypal-fan|Tim|', 'calm-lake|Tim|I like porn', 'calm-lake|Tim|Reads feeds.'])
  })

  it('refuses links in the description without asking the model', async () => {
    for (const description of ['See https://x.example/', 'www.example.org', 'Find me at tim.dev', 'mail ME at Tim.Example.COM'])
      expect((await register('m-10', 'link-lover', 'Tim', { description })).body, description).toMatchObject({ error: 'refused_content', field: 'description' })
    expect((await register('m-10', 'link-lover', 'Tim', { description: 'I write Node.js, e.g. for fun. 3.5 stars.' })).status).toBe(201)
    expect(asked).toEqual(['link-lover|Tim|I write Node.js, e.g. for fun. 3.5 stars.'])
  })

  it('refuses everything to a user after CHECKS_PER_USER ratings, until the oldest is 24 hours old', async () => {
    useVars({ NAME_MODERATION_API_KEY: 'sk-test', CHECKS_PER_USER: '2' })
    // Free checks don't count.
    expect((await check('www', 'm-4')).body.reason).toBe('reserved')
    expect([(await check('first-one', 'm-4')).status, (await check('second-one', 'm-4')).status]).toEqual([200, 200])
    // Now nothing at all, not even what would cost nothing.
    for (const r of [await check('third-one', 'm-4'), await check('first-one', 'm-4'), await check('www', 'm-4'), await register('m-4', 'first-one')]) {
      expect([r.status, r.body.error]).toEqual([429, 'too_many_checks'])
      expect(Number(r.res.headers.get('retry-after'))).toBeGreaterThan(86000)
      expect(Number(r.res.headers.get('retry-after'))).toBeLessThanOrEqual(86400)
    }
    expect((await check('third-one', 'm-5')).status).toBe(200)
    // Once the oldest rating is a day old, there is one again.
    await (env as any).DIRECTORY.prepare("UPDATE check_log SET at = at - 86400000 WHERE user_id = 'm-4' AND at = (SELECT MIN(at) FROM check_log WHERE user_id = 'm-4')").run()
    expect((await check('fourth-one', 'm-4')).status).toBe(200)
    expect((await check('another-one', 'm-4')).status).toBe(429)

    // And for all users per day: four ratings so far.
    useVars({ NAME_MODERATION_API_KEY: 'sk-test', NAME_CHECKS_PER_DAY_TOTAL: '5' })
    expect((await check('fifth-one', 'm-6')).status).toBe(200)
    expect((await check('sixth-one', 'm-7')).body.error).toBe('too_many_checks')
    expect(asked).toEqual(['first-one', 'second-one', 'third-one', 'fourth-one', 'fifth-one'])
  })

  it('answers 503 when the model gives no verdict, and asks again next time', async () => {
    for (const name of ['will-fail', 'junk-answer']) {
      const r = await check(name)
      expect([r.status, r.body.error], name).toEqual([503, 'moderation_unavailable'])
    }
    await check('will-fail')
    expect(asked).toEqual(['will-fail', 'junk-answer', 'will-fail'])
  })

  it('needs a userId to check names, and is off without an API key', async () => {
    expect((await api('GET', '/names/some-name')).status).toBe(400)
    useVars()
    expect((await api('GET', '/names/some-name')).body.available).toBe(true)
    expect((await register('m-8', 'unrated-porn-name')).status).toBe(201)
    expect(asked).toEqual([])
  })
})
