import { describe, expect, it } from 'vitest'
import { randomToken, sign, verify } from '../src/crypto'
import {
  authenticationOptions, type ChallengePurpose, type ChallengeStore, parsePasskeyResponse, type Passkey, registrationOptions,
  type RelyingParty, verifyAssertion, verifyRegistration,
} from '../src/passkeys'
import { Authenticator } from './authenticator'

const rp: RelyingParty = { id: 'tim.example.com', name: 'PUPS tim.example.com', origin: 'https://id.tim.example.com' }
const user = { name: 'tim.example.com', displayName: 'tim.example.com' }

/** Stored random challenges, as pups-cloudflare keeps them. */
function storedChallenges(): ChallengeStore {
  const open = new Map<string, ChallengePurpose>()
  return {
    async issue(purpose) {
      const c = randomToken()
      open.set(c, purpose)
      return c
    },
    async take(c, purpose) {
      const ok = open.get(c) == purpose
      open.delete(c)
      return ok
    },
  }
}

/** Signed challenges with a single-use nonce, as pups-bunny makes them: not base64url, with dots. */
function signedChallenges(): ChallengeStore {
  const used = new Set<string>()
  return {
    issue: purpose => sign({ purpose, nonce: randomToken(16), exp: Date.now() + 60_000 }, 'secret'),
    async take(c, purpose) {
      const v = await verify<{ purpose: string; nonce: string; exp: number }>(c, 'secret')
      if (v?.purpose != purpose || used.has(v.nonce)) return false
      used.add(v.nonce)
      return true
    },
  }
}

async function register(challenges: ChallengeStore, a = new Authenticator(rp.origin)): Promise<[Authenticator, Passkey]> {
  const passkey = await verifyRegistration(await a.create(await registrationOptions(rp, user, [], challenges)), rp, challenges)
  if (typeof passkey == 'string') throw new Error(passkey)
  return [a, passkey]
}

const assertion = async (a: Authenticator, passkeys: Passkey[], challenges: ChallengeStore, origin?: string) =>
  parsePasskeyResponse(await a.get(await authenticationOptions(rp, passkeys, challenges), rp.id, origin))!

for (const [name, store] of [['stored challenges', storedChallenges], ['signed challenges', signedChallenges]] as const) {
  describe(`passkeys with ${name}`, () => {
    it('registers a passkey and signs in with it', async () => {
      const challenges = store()
      const [a, passkey] = await register(challenges)
      expect(passkey).toMatchObject({ counter: 0, transports: ['internal'] })
      const r = await verifyAssertion(await assertion(a, [passkey], challenges), rp, [passkey], challenges)
      expect(r?.passkey.id).toBe(passkey.id)
      expect(r?.counter).toBe(1)
    })

    it('uses every challenge once', async () => {
      const challenges = store()
      const [a, passkey] = await register(challenges)
      const response = await assertion(a, [passkey], challenges)
      expect(await verifyAssertion(response, rp, [passkey], challenges)).toBeDefined()
      expect(await verifyAssertion(response, rp, [passkey], challenges)).toBeUndefined()
    })

    it('refuses a registration challenge for an assertion, and the other way round', async () => {
      const challenges = store()
      const [a, passkey] = await register(challenges)
      const options = await registrationOptions(rp, user, [passkey], challenges)
      const response = parsePasskeyResponse(await a.get(options, rp.id))!
      expect(await verifyAssertion(response, rp, [passkey], challenges)).toBeUndefined()
      const other = new Authenticator(rp.origin)
      expect(await verifyRegistration(await other.create({ ...await authenticationOptions(rp, [passkey], challenges), rp: { id: rp.id } }), rp, challenges))
        .toBe('The passkey registration expired; try again')
    })

    it('refuses another origin and an unknown passkey', async () => {
      const challenges = store()
      const [a, passkey] = await register(challenges)
      expect(await verifyAssertion(await assertion(a, [passkey], challenges, 'https://evil.example'), rp, [passkey], challenges)).toBeUndefined()
      const [b] = await register(challenges)
      expect(await verifyAssertion(await assertion(b, [passkey], challenges), rp, [passkey], challenges)).toBeUndefined()
      const c = new Authenticator('https://evil.example')
      expect(await verifyRegistration(await c.create(await registrationOptions(rp, user, [], challenges)), rp, challenges))
        .toMatch(/^The passkey registration could not be verified/)
    })
  })
}

describe('passkey options and responses', () => {
  it('has no request options without passkeys, and excludes existing passkeys from registration', async () => {
    const challenges = storedChallenges()
    expect(await authenticationOptions(rp, [], challenges)).toBeUndefined()
    const existing = { id: 'abc', publicKey: 'AAAA', counter: 0, transports: ['usb'] }
    const options = await registrationOptions(rp, user, [existing], challenges) as any
    expect(options.excludeCredentials).toEqual([{ id: 'abc', type: 'public-key', transports: ['usb'] }])
    expect(options.authenticatorSelection.userVerification).toBe('required')
    const a = await registrationOptions(rp, { ...user, id: 'member-1' }, [], challenges) as any
    const b = await registrationOptions(rp, { ...user, id: 'member-1' }, [], challenges) as any
    expect(a.user.id).toBe(b.user.id)
    expect(a.user.id).not.toBe(options.user.id)
  })

  it('parses only JSON objects', () => {
    expect(parsePasskeyResponse('{"id":"x"}')).toEqual({ id: 'x' })
    for (const bad of ['', 'nope', '[1]', 'null', '42']) expect(parsePasskeyResponse(bad)).toBeUndefined()
  })

  it('reports malformed registrations', async () => {
    const challenges = storedChallenges()
    expect(await verifyRegistration('nope', rp, challenges)).toBe('Invalid passkey registration')
    expect(await verifyRegistration('{"response":{}}', rp, challenges)).toBe('The passkey registration expired; try again')
  })
})
