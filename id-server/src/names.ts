import type { Config, Env } from './config'
import { countCheck, isTaken, pruneChecks, putVerdict, verdictOf } from './directory'
import { ApiError } from './errors'
import { type NameCategory, rateName } from './moderation'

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

export type NameProblem = 'invalid' | 'reserved'

/** What keeps a name from being registered, before looking at the directory; undefined if nothing does. */
export function nameProblem(name: string, c: Config): NameProblem | undefined {
  if (name.length < c.nameMin || name.length > c.nameMax || !/^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(name) || name.includes('--'))
    return 'invalid'
  if (RESERVED.has(name) || c.reserved.has(name)) return 'reserved'
}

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

/**
 * Whether a name can be registered on a domain, cheapest check first: the rules, the reserved list, the directory,
 * then the language model (moderation.ts), if it is configured. A name the model rated once is never rated again;
 * new ratings count against the user's and everybody's limit of the day. Undefined if the name can be registered.
 * Throws ApiError 400 without a user while moderation is on, 429 over a limit, 503 if the model gave no answer.
 */
export async function checkName(name: string, domain: string, userId: string | undefined, env: Env, c: Config): Promise<Refusal | undefined> {
  const problem = nameProblem(name, c)
  if (problem == 'invalid') return { reason: problem, message: `A name has ${c.nameMin} to ${c.nameMax} characters: a-z, 0-9 and single hyphens inside` }
  if (problem) return { reason: problem, message: 'This name is reserved' }
  if (await isTaken(env.DIRECTORY, `${name}.${domain}`, c)) return { reason: 'taken', message: 'This name is taken' }
  if (!c.moderation.apiKey) return
  if (!userId) throw new ApiError(400, 'invalid_request', 'userId is required to check names')
  const refused = (v: { category: string; reason: string }): Refusal =>
    ({ reason: 'refused', category: v.category as NameCategory, message: v.reason || 'This name is not allowed' })
  const known = await verdictOf(env.DIRECTORY, name)
  if (known) return known.allowed ? undefined : refused(known)
  const now = Date.now(), day = utcDay(now)
  const [mine, all] = await countCheck(env.DIRECTORY, userId, day)
  if (Math.random() < 0.01) await pruneChecks(env.DIRECTORY, utcDay(now - 86400_000))
  if ((c.checksPerDay && mine > c.checksPerDay) || (c.checksPerDayTotal && all > c.checksPerDayTotal)) {
    const retryAfter = Math.ceil((Date.parse(`${day}T00:00:00Z`) + 86400_000 - now) / 1000)
    throw new ApiError(429, 'too_many_checks', mine > c.checksPerDay && c.checksPerDay
      ? `At most ${c.checksPerDay} new names can be checked per day` : 'Too many names were checked today. Try again tomorrow.',
      {}, { 'retry-after': String(retryAfter) })
  }
  const verdict = await rateName(name, domain, c)
  if (!verdict) throw new ApiError(503, 'moderation_unavailable', 'The name could not be checked. Try again later.', {}, { 'retry-after': '60' })
  await putVerdict(env.DIRECTORY, name, verdict, c.moderation.model, now)
  return verdict.allowed ? undefined : refused(verdict)
}
