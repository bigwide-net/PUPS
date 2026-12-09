import { env } from 'cloudflare:workers'
import { afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { api, mockFetch, register, useVars, web } from './helpers'

const MODEL = 'https://openrouter.ai/api/v1/chat/completions'
/** The names the fake model was asked about, and what it got. */
const asked: string[] = []
let lastRequest: any

/** A fake model: refuses names with "porn" (adult) and "paypal" (misleading), fails for "fail", babbles for "junk". */
function fakeModel() {
  web.set(MODEL, async req => {
    lastRequest = await req.json()
    const { name } = JSON.parse(lastRequest.messages[1].content)
    asked.push(name)
    if (name.includes('fail')) return Response.json({ error: { message: 'overloaded' } }, { status: 503 })
    const verdict = name.includes('porn') ? { allowed: false, category: 'adult', reason: 'Sexual.' }
      : name.includes('paypal') ? { allowed: false, category: 'misleading', reason: 'Impersonates PayPal.' }
      : { allowed: true, category: 'none', reason: 'An ordinary name.' }
    const content = name.includes('junk') ? 'I think it is fine.' : `Sure: ${JSON.stringify(verdict)}`
    return Response.json({ choices: [{ message: { content } }], usage: { total_tokens: 120 } })
  })
}

const check = (name: string, userId = 'm-1') => api('GET', `/names/${name}?userId=${userId}`)
const resetCounts = () => (env as any).DIRECTORY.prepare('DELETE FROM name_checks').run()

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
    expect(lastRequest).toMatchObject({ model: 'openai/gpt-5-nano', reasoning: { effort: 'minimal' } })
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

  it('refuses registrations and renames of refused names', async () => {
    const r = await register('m-3', 'paypal-help')
    expect([r.status, r.body.error, r.body.category, r.body.message]).toEqual([422, 'refused_name', 'misleading', 'Impersonates PayPal.'])
    expect((await register('m-3', 'calm-lake')).status).toBe(201)
    const renamed = await api('POST', '/users/m-3/rename', { name: 'paypal-support' })
    expect([renamed.status, renamed.body.error]).toEqual([422, 'refused_name'])
    // A user who has an id spends nothing on registering another.
    expect((await register('m-3', 'another-name')).body.error).toBe('user_exists')
    expect(asked).toEqual(['paypal-help', 'calm-lake', 'paypal-support'])
  })

  it('limits the names a user, and all users, can have rated per day', async () => {
    useVars({ NAME_MODERATION_API_KEY: 'sk-test', NAME_CHECKS_PER_DAY: '2' })
    expect([(await check('first-one', 'm-4')).status, (await check('second-one', 'm-4')).status]).toEqual([200, 200])
    const over = await check('third-one', 'm-4')
    expect([over.status, over.body.error]).toEqual([429, 'too_many_checks'])
    expect(Number(over.res.headers.get('retry-after'))).toBeGreaterThan(0)
    expect(Number(over.res.headers.get('retry-after'))).toBeLessThanOrEqual(86400)
    expect((await check('first-one', 'm-4')).status).toBe(200)
    expect((await check('third-one', 'm-5')).status).toBe(200)
    expect(asked).toEqual(['first-one', 'second-one', 'third-one'])

    // Four counted so far, the refused attempt included.
    useVars({ NAME_MODERATION_API_KEY: 'sk-test', NAME_CHECKS_PER_DAY_TOTAL: '5' })
    expect((await check('fourth-one', 'm-6')).status).toBe(200)
    expect((await check('fifth-one', 'm-7')).body.error).toBe('too_many_checks')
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
