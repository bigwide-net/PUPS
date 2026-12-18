import {
  generateAuthenticationOptions, generateRegistrationOptions, verifyAuthenticationResponse, verifyRegistrationResponse,
} from '@simplewebauthn/server'
import { b64url, fromB64url } from './crypto'

/**
 * Passkey ceremonies (WebAuthn), without knowing whose passkeys they are: one owner (PUPS) or several members
 * (Masthead). The server keeps the passkeys and the challenges; this module creates the options and checks the
 * responses. User verification is always required.
 */

export interface Passkey {
  id: string
  /** base64url of the COSE public key. */
  publicKey: string
  counter: number
  transports: string[]
}

export type ChallengePurpose = 'auth' | 'register'

/**
 * Issues WebAuthn challenges and consumes each one once. A challenge is any UTF-8 string, e.g. a random token that the
 * server stores, or a signed value with a nonce. How long it is valid is up to the server; CHALLENGE_TTL is the default.
 */
export interface ChallengeStore {
  issue(purpose: ChallengePurpose): Promise<string>
  /** True for a challenge issued for this purpose that hasn't expired and wasn't taken before, then never again. */
  take(challenge: string, purpose: ChallengePurpose): Promise<boolean>
}

export interface RelyingParty {
  /** The domain the passkeys belong to, e.g. `tim.example.com`. Pages on its subdomains can use them too. */
  id: string
  /** Shown by the authenticator, e.g. `PUPS tim.example.com`. */
  name: string
  /** The origin of the pages that run the ceremonies, e.g. `https://id.tim.example.com`. */
  origin: string
}

export const CHALLENGE_TTL = 10 * 60_000

/** Request options for an assertion with one of `passkeys`, or undefined if there are none. */
export async function authenticationOptions(rp: RelyingParty, passkeys: Passkey[], challenges: ChallengeStore): Promise<object | undefined> {
  if (!passkeys.length) return
  return generateAuthenticationOptions({
    rpID: rp.id,
    userVerification: 'required',
    allowCredentials: passkeys.map(p => ({ id: p.id, transports: p.transports as any })),
    challenge: await challenges.issue('auth'),
    timeout: 120_000,
  })
}

/**
 * Creation options for a new passkey of `user`. `existing` passkeys can't be registered again. `user.id` should be
 * stable for a user with several passkeys, so that authenticators keep them apart from other users' (default: random).
 */
export async function registrationOptions(rp: RelyingParty, user: { id?: string; name: string; displayName: string }, existing: Passkey[],
  challenges: ChallengeStore): Promise<object> {
  return generateRegistrationOptions({
    rpName: rp.name,
    rpID: rp.id,
    ...user.id && { userID: Uint8Array.from(new TextEncoder().encode(user.id)) },
    userName: user.name,
    userDisplayName: user.displayName,
    attestationType: 'none',
    authenticatorSelection: { residentKey: 'preferred', userVerification: 'required' },
    excludeCredentials: existing.map(p => ({ id: p.id, transports: p.transports as any })),
    challenge: await challenges.issue('register'),
    timeout: 300_000,
  })
}

/** A passkey response from the browser (JSON), or undefined if it isn't one. */
export function parsePasskeyResponse(json: string): Record<string, any> | undefined {
  try {
    const r = JSON.parse(json)
    return r && typeof r == 'object' && !Array.isArray(r) ? r : undefined
  } catch {
    return
  }
}

/** The challenge in a response's clientDataJSON, as sent: base64url of the challenge string. */
const challengeOf = (response: Record<string, any>): string | undefined => {
  try {
    const c = JSON.parse(new TextDecoder().decode(fromB64url(response.response.clientDataJSON))).challenge
    return typeof c == 'string' ? c : undefined
  } catch {
    return
  }
}

/** Takes the response's challenge from the store. Returns it as sent, for the verification, or undefined. */
async function take(response: Record<string, any>, purpose: ChallengePurpose, challenges: ChallengeStore): Promise<string | undefined> {
  const sent = challengeOf(response)
  if (!sent) return
  let challenge: string
  try {
    challenge = new TextDecoder('utf-8', { fatal: true, ignoreBOM: false }).decode(fromB64url(sent))
  } catch {
    return
  }
  return await challenges.take(challenge, purpose) ? sent : undefined
}

/** Verifies a passkey registration (JSON from the browser). Returns the new passkey, or an error message. */
export async function verifyRegistration(json: string, rp: RelyingParty, challenges: ChallengeStore): Promise<Passkey | string> {
  const response = parsePasskeyResponse(json)
  if (!response) return 'Invalid passkey registration'
  const challenge = await take(response, 'register', challenges)
  if (!challenge) return 'The passkey registration expired; try again'
  try {
    const v = await verifyRegistrationResponse({
      response: response as any, expectedChallenge: challenge, expectedOrigin: rp.origin, expectedRPID: rp.id, requireUserVerification: true,
    })
    if (!v.verified) return 'The passkey registration could not be verified'
    const c = v.registrationInfo.credential
    return { id: c.id, publicKey: b64url(c.publicKey), counter: c.counter, transports: c.transports ?? [] }
  } catch (e) {
    return `The passkey registration could not be verified: ${(e as Error).message}`
  }
}

/**
 * Verifies an assertion (a parsed response, see parsePasskeyResponse) with one of `passkeys`. Returns the passkey and
 * its new signature counter, which the server stores, or undefined if the assertion fails for any reason.
 */
export async function verifyAssertion<P extends Passkey>(response: Record<string, any>, rp: RelyingParty, passkeys: P[],
  challenges: ChallengeStore): Promise<{ passkey: P; counter: number } | undefined> {
  const passkey = passkeys.find(p => p.id == response.id)
  if (!passkey) return
  const challenge = await take(response, 'auth', challenges)
  if (!challenge) return
  try {
    const v = await verifyAuthenticationResponse({
      response: response as any, expectedChallenge: challenge, expectedOrigin: rp.origin, expectedRPID: rp.id, requireUserVerification: true,
      credential: { id: passkey.id, publicKey: fromB64url(passkey.publicKey), counter: passkey.counter, transports: passkey.transports as any },
    })
    if (v.verified) return { passkey, counter: v.authenticationInfo.newCounter }
  } catch {}
}
