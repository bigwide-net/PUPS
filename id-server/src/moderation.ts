import { sanitizeText } from 'pups-ui'
import type { Config } from './config'

/**
 * A language model rates what an id publishes: its name, and its whole profile (name, display name, description), so
 * adult, offensive and misleading ones are refused. One chat completion per rating, through an OpenAI-compatible API
 * (OpenRouter by default), shaped like pups-inbox's comment moderation. names.ts remembers the verdicts and limits how
 * many ratings each user can have.
 */

export type NameCategory = 'adult' | 'offensive' | 'misleading' | 'none'

export interface NameVerdict {
  allowed: boolean
  category: NameCategory
  reason: string
}

const CATEGORIES = new Set(['adult', 'offensive', 'misleading', 'none'])
const MAX_ANSWER_TOKENS = 300
const TIMEOUT_MS = 15_000

const prompt = (domain: string) => `You review the names that users choose for their personal subdomain on ${domain}, such as "tim.${domain}". \
The name is the user's public identity on the web: it appears next to everything they post and comment on other websites.

Refuse names that are:
- adult: sexual or pornographic, including allusions, euphemisms and misspellings;
- offensive: slurs, insults, hate or harassment against people or groups, glorifying violence, crime or drugs, profanity;
- misleading: impersonating brands, companies, organizations, governments, public figures or celebrities, or the staff and \
services of ${domain} or Downread (e.g. "paypal-support", "official-bbc", "downread-team"), or suggesting an official role \
(e.g. "support", "moderator", "security-team").

Allow everything else: ordinary words, given names and surnames, nicknames, invented words and their combinations, also when \
they happen to resemble something else. Names may combine words without separators or with hyphens, in any language; read them \
all ways that are plausible.

Answer with a JSON object only, without any other text: {"allowed": <true or false>, "category": "<adult, offensive, \
misleading, or none if allowed>", "reason": "<one short sentence>"}`

/** The texts of a profile, as they are published. */
export interface ProfileTexts {
  name: string
  displayName: string
  description: string
}

export type ProfileField = keyof ProfileTexts

export interface ProfileVerdict extends NameVerdict {
  /** The text a refusal is about; 'name' when allowed. */
  field: ProfileField
}

const FIELDS = new Set<string>(['name', 'displayName', 'description'])

const profilePrompt = (domain: string) => `You review the public profiles of users of ${domain}. A profile has three texts:
- "name": the user's subdomain, such as "tim" for "tim.${domain}";
- "displayName": the name shown next to everything they post and comment on other websites; it doesn't have to be a real name;
- "description": a short text about the user (may be empty).
All three are the user's public identity on the web.

Refuse a profile if any of the texts is:
- adult: sexual or pornographic, including allusions, euphemisms and misspellings;
- offensive: slurs, insults, hate or harassment against people or groups, glorifying violence, crime or drugs, profanity;
- misleading: impersonating brands, companies, organizations, governments, public figures or celebrities, or the staff and \
services of ${domain} or Downread (e.g. "paypal-support", "Official BBC", "Downread Team"), or suggesting an official role \
(e.g. "support", "moderator", "security team").

Allow everything else: ordinary words, given names and surnames, nicknames, invented words and their combinations, also when \
they happen to resemble something else, in any language. Names may combine words without separators or with hyphens; read them \
all ways that are plausible. A description may say anything else about the person, their interests and their work.

Answer with a JSON object only, without any other text: {"allowed": <true or false>, "field": "<name, displayName or \
description: the text a refusal is about, the worst one if several are; name if allowed>", "category": "<adult, offensive, \
misleading, or none if allowed>", "reason": "<one short sentence for the user>"}`

/** The first JSON object in the model's answer, if it has a boolean `allowed`. */
function answerObject(text: string): any {
  const start = text.indexOf('{'), end = text.lastIndexOf('}')
  let j: any
  try {
    j = start < 0 || end < start ? undefined : JSON.parse(text.slice(start, end + 1))
  } catch {}
  return typeof j?.allowed == 'boolean' ? j : undefined
}

/** The verdict in the model's answer about a profile. Undefined if there is none. */
export function parseProfileVerdict(text: string): ProfileVerdict | undefined {
  const j = answerObject(text)
  const v = j && parseVerdict(text)
  return v && { ...v, field: !v.allowed && FIELDS.has(j.field) ? j.field : 'name' }
}

/** The verdict in the model's answer: the first JSON object in it. Undefined if there is none. */
export function parseVerdict(text: string): NameVerdict | undefined {
  const j = answerObject(text)
  if (!j) return
  const category: NameCategory = j.allowed ? 'none' : CATEGORIES.has(j.category) && j.category != 'none' ? j.category : 'offensive'
  return { allowed: j.allowed, category, reason: sanitizeText(j.reason, 200) ?? '' }
}

/** Asks the model; its answer through `parse`. Undefined if it couldn't be asked or gave no usable answer. */
async function ask<T>(system: string, user: unknown, parse: (text: string) => T | undefined, c: Config, fetchFn: typeof fetch): Promise<T | undefined> {
  const m = c.moderation
  const body = JSON.stringify({
    model: m.model,
    messages: [{ role: 'system', content: system }, { role: 'user', content: JSON.stringify(user) }],
    max_tokens: MAX_ANSWER_TOKENS,
    // As little reasoning as possible from OpenRouter; other APIs may refuse fields they don't know.
    ...new URL(m.endpoint).hostname == 'openrouter.ai' && { reasoning: { effort: 'minimal' } },
  })
  try {
    const res = await fetchFn(`${m.endpoint.replace(/\/+$/, '')}/chat/completions`, {
      method: 'POST', body, signal: AbortSignal.timeout(TIMEOUT_MS),
      headers: { authorization: `Bearer ${m.apiKey}`, 'content-type': 'application/json', accept: 'application/json' },
    })
    const answer: any = await res.json().catch(() => undefined)
    const content = answer?.choices?.[0]?.message?.content
    const verdict = res.ok && typeof content == 'string' ? parse(content) : undefined
    if (verdict == undefined) console.error('moderation', res.status, JSON.stringify(answer?.error ?? content ?? null).slice(0, 300))
    return verdict
  } catch (e) {
    console.error('moderation', (e as Error).message)
  }
}

/** Asks the model about a name alone (the quick check while it is chosen). */
export const rateName = (name: string, domain: string, c: Config, fetchFn: typeof fetch = fetch): Promise<NameVerdict | undefined> =>
  ask(prompt(domain), { name }, parseVerdict, c, fetchFn)

/** Asks the model about a whole profile, in one call: which text, if any, can't be published. */
export const rateProfile = (p: ProfileTexts, domain: string, c: Config, fetchFn: typeof fetch = fetch): Promise<ProfileVerdict | undefined> =>
  ask(profilePrompt(domain), { name: p.name, displayName: p.displayName, description: p.description }, parseProfileVerdict, c, fetchFn)
