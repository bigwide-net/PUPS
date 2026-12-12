import type { Config, Env } from './config'
import { checksSince, isTaken, logCheck, profileVerdictOf, pruneChecks, putProfileVerdict, putVerdict, verdictOf } from './directory'
import { ApiError } from './errors'
import { type NameCategory, type ProfileField, type ProfileTexts, rateName, rateProfile } from './moderation'

/**
 * Names of ids: a DNS label of NAME_MIN_LENGTH to NAME_MAX_LENGTH characters, a-z, 0-9 and hyphens, no hyphen at
 * either end, and no two in a row (which also keeps out IDNA's `xn--`). Some names are reserved for the domain itself
 * or could mislead.
 */
const RESERVED = new Set([
  'about', 'abuse', 'account', 'accounts', 'admin', 'administrator', 'api', 'app', 'apps', 'assets', 'auth', 'autoconfig',
  'autodiscover', 'blog', 'cdn', 'dev', 'docs', 'downread', 'dwnrd', 'email', 'feed', 'feeds', 'ftp', 'help', 'hostmaster',
  'id', 'ids', 'imap', 'inbox', 'info', 'localhost', 'login', 'mail', 'mention', 'mentions', 'mx', 'news', 'noreply', 'ns',
  'ns1', 'ns2', 'ns3', 'ns4', 'official', 'pop', 'pop3', 'postmaster', 'posts', 'pups', 'root', 'security', 'smtp', 'staging',
  'static', 'status', 'support', 'system', 'test', 'webmail', 'webmaster', 'wpad', 'www',
])

/**
 * Words that pose as staff or as the service: no name may contain them as a part between hyphens ("admin-tim",
 * "tim-support"), or begin with the first few ("administrator2", "downreadfan").
 */
const RESERVED_PARTS = new Set([
  'abuse', 'admin', 'admins', 'administrator', 'downread', 'dwnrd', 'helpdesk', 'mod', 'moderator', 'moderators', 'official',
  'postmaster', 'root', 'security', 'staff', 'support', 'sysadmin', 'webmaster',
])
const RESERVED_PREFIXES = ['admin', 'downread', 'dwnrd', 'moderator', 'official', 'sysadmin']

/** A reserved name of RESERVED_NAMES: a name, or a pattern with `*` for any characters ("admin-*", "*-team"). */
const matches = (name: string, pattern: string) => pattern.includes('*')
  ? new RegExp(`^${pattern.split('*').map(p => p.replace(/[.+?^${}()|[\]\\-]/g, '\\$&')).join('.*')}$`).test(name)
  : name == pattern

export type NameProblem = 'invalid' | 'reserved'

/** What keeps a name from being registered, before looking at the directory; undefined if nothing does. */
export function nameProblem(name: string, c: Config): NameProblem | undefined {
  if (name.length < c.nameMin || name.length > c.nameMax || !/^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(name) || name.includes('--'))
    return 'invalid'
  if (RESERVED.has(name) || name.split('-').some(part => RESERVED_PARTS.has(part)) || RESERVED_PREFIXES.some(p => name.startsWith(p))
    || [...c.reserved].some(pattern => matches(name, pattern)))
    return 'reserved'
}

/** Common top-level domains: "example.com" in a description is a link, "Node.js" isn't. */
const TLDS = 'com|net|org|info|biz|io|co|me|app|dev|ai|xyz|site|online|link|blog|page|tv|gg|ly|eu|de|uk|fr|nl|at|ch|es|it|us|ru|cn|in|jp|br|pl|be|se|no|dk|fi|social|net'
const URL_LIKE = new RegExp(`(?:[a-z][a-z0-9+.-]*://|\\bwww\\.|\\b[a-z0-9-]+(?:\\.[a-z0-9-]+)*\\.(?:${TLDS})\\b)`, 'i')

/** Whether a description contains a URL or a web address, which it must not. */
export const hasUrl = (text: string) => URL_LIKE.test(text)

/** The name and domain of a host of an id, if it is one: `<name>.<domain>` with a configured domain. */
export function idOfHost(host: string, c: Config): { name: string; domain: string } | undefined {
  host = host.toLowerCase()
  for (const domain of c.domains)
    if (host.endsWith(`.${domain}`)) {
      const name = host.slice(0, -domain.length - 1)
      return name.includes('.') ? undefined : { name, domain }
    }
}

/** Why a name can't be registered. */
export interface Refusal {
  reason: NameProblem | 'taken' | 'refused'
  category?: NameCategory
  message: string
}

const utcDay = (ms: number) => new Date(ms).toISOString().slice(0, 10)
const DAY_MS = 86400_000

const tooMany = (message: string, until: number, now: number) =>
  new ApiError(429, 'too_many_checks', message, {}, { 'retry-after': String(Math.max(1, Math.ceil((until - now) / 1000))) })

/**
 * Refuses everything to a user who had CHECKS_PER_USER ratings in the last 24 hours, until the oldest of them is 24
 * hours old. Only while moderation is on: the limit is there for its cost.
 */
async function assertCanCheck(userId: string, env: Env, c: Config, now = Date.now()) {
  if (!c.checksPerUser) return
  const recent = await checksSince(env.DIRECTORY, userId, now - DAY_MS)
  if (recent.length < c.checksPerUser) return
  const until = recent[recent.length - c.checksPerUser]! + DAY_MS
  throw tooMany(`You can have at most ${c.checksPerUser} names or profiles checked in 24 hours. Try again later.`, until, now)
}

/** Counts a rating by the model, for the user and for everybody; refuses it if everybody's limit of the day is reached. */
async function spendCheck(userId: string, env: Env, c: Config, now = Date.now()) {
  const day = utcDay(now)
  const all = await logCheck(env.DIRECTORY, userId, now, day)
  if (Math.random() < 0.01) await pruneChecks(env.DIRECTORY, now - DAY_MS, utcDay(now - DAY_MS))
  if (c.checksPerDayTotal && all > c.checksPerDayTotal)
    throw tooMany('Too many names were checked today. Try again tomorrow.', Date.parse(`${day}T00:00:00Z`) + DAY_MS, now)
}

const refusedBy = (v: { category: string; reason: string }, fallback: string) =>
  ({ category: v.category as NameCategory, message: v.reason || fallback })

/**
 * Whether a name can be registered on a domain, cheapest check first: the rules, the reserved list, the directory,
 * then, with `rate`, the language model (moderation.ts), if it is configured. A name the model rated once is never
 * rated again. While moderation is on, a user over the limit (assertCanCheck) gets nothing checked at all. Undefined
 * if the name can be registered. Throws ApiError 400 without a user while moderation is on, 429 over a limit, 503 if
 * the model gave no answer.
 */
export async function checkName(name: string, domain: string, userId: string | undefined, env: Env, c: Config, rate = true): Promise<Refusal | undefined> {
  if (c.moderation.apiKey) {
    if (!userId) throw new ApiError(400, 'invalid_request', 'userId is required to check names')
    await assertCanCheck(userId, env, c)
  }
  const problem = nameProblem(name, c)
  if (problem == 'invalid') return { reason: problem, message: `A name has ${c.nameMin} to ${c.nameMax} characters: a-z, 0-9 and single hyphens inside` }
  if (problem) return { reason: problem, message: 'This name is reserved' }
  if (await isTaken(env.DIRECTORY, `${name}.${domain}`, c)) return { reason: 'taken', message: 'This name is taken' }
  if (!c.moderation.apiKey) return
  const known = await verdictOf(env.DIRECTORY, name)
  if (known) return known.allowed ? undefined : { reason: 'refused', ...refusedBy(known, 'This name is not allowed') }
  if (!rate) return
  const now = Date.now()
  await spendCheck(userId!, env, c, now)
  const verdict = await rateName(name, domain, c)
  if (!verdict) throw new ApiError(503, 'moderation_unavailable', 'The name could not be checked. Try again later.', {}, { 'retry-after': '60' })
  await putVerdict(env.DIRECTORY, name, verdict, c.moderation.model, now)
  return verdict.allowed ? undefined : { reason: 'refused', ...refusedBy(verdict, 'This name is not allowed') }
}

/** Why a profile can't be published, and which of its texts. */
export interface ProfileRefusal {
  field: ProfileField
  category: NameCategory
  message: string
}

const PROFILE_KEY_VERSION = 'v1'
const profileKey = async (p: ProfileTexts) => [...new Uint8Array(await crypto.subtle.digest('SHA-256',
  new TextEncoder().encode(JSON.stringify([PROFILE_KEY_VERSION, p.name, p.displayName, p.description]))))]
  .map(b => b.toString(16).padStart(2, '0')).join('')

/**
 * Whether a profile can be published: a description without URLs, then the language model about all three texts in
 * one call, if it is configured. Call checkName (without `rate`) first for the name's own rules. Verdicts are kept by a
 * hash of the texts, so an unchanged profile costs nothing; a name refused before is refused without asking. Throws
 * like checkName.
 */
export async function checkProfile(p: ProfileTexts, domain: string, userId: string, env: Env, c: Config): Promise<ProfileRefusal | undefined> {
  if (hasUrl(p.description)) return { field: 'description', category: 'misleading', message: 'The text about you can\'t contain links or web addresses.' }
  if (!c.moderation.apiKey) return
  await assertCanCheck(userId, env, c)
  const knownName = await verdictOf(env.DIRECTORY, p.name)
  if (knownName && !knownName.allowed) return { field: 'name', ...refusedBy(knownName, 'This name is not allowed') }
  const key = await profileKey(p)
  const known = await profileVerdictOf(env.DIRECTORY, key)
  if (known) return known.allowed ? undefined : { field: known.field as ProfileField, ...refusedBy(known, 'This is not allowed') }
  const now = Date.now()
  await spendCheck(userId, env, c, now)
  const verdict = await rateProfile(p, domain, c)
  if (!verdict) throw new ApiError(503, 'moderation_unavailable', 'This could not be checked. Try again later.', {}, { 'retry-after': '60' })
  await putProfileVerdict(env.DIRECTORY, key, verdict, c.moderation.model, now)
  // The name was rated with the rest: remember a refusal of it, and that it passed, for the quick checks.
  if (!knownName && (verdict.allowed || verdict.field == 'name'))
    await putVerdict(env.DIRECTORY, p.name, verdict, c.moderation.model, now)
  return verdict.allowed ? undefined : { field: verdict.field, ...refusedBy(verdict, 'This is not allowed') }
}
