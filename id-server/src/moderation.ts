import { sanitizeText } from 'pups-ui'
import type { Config } from './config'

/**
 * A language model rates new names: names of ids are public identities, so adult, offensive and misleading ones are
 * refused. One chat completion per name, through an OpenAI-compatible API (OpenRouter by default), shaped like
 * pups-inbox's comment moderation. names.ts remembers the verdicts and limits how many names each user has rated.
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

/** The verdict in the model's answer: the first JSON object in it. Undefined if there is none. */
export function parseVerdict(text: string): NameVerdict | undefined {
  const start = text.indexOf('{'), end = text.lastIndexOf('}')
  let j: any
  try {
    j = start < 0 || end < start ? undefined : JSON.parse(text.slice(start, end + 1))
  } catch {}
  if (typeof j?.allowed != 'boolean') return
  const category: NameCategory = j.allowed ? 'none' : CATEGORIES.has(j.category) && j.category != 'none' ? j.category : 'offensive'
  return { allowed: j.allowed, category, reason: sanitizeText(j.reason, 200) ?? '' }
}

/** Asks the model about a name. Undefined if it couldn't be asked or gave no usable answer. */
export async function rateName(name: string, domain: string, c: Config, fetchFn: typeof fetch = fetch): Promise<NameVerdict | undefined> {
  const m = c.moderation
  const body = JSON.stringify({
    model: m.model,
    messages: [{ role: 'system', content: prompt(domain) }, { role: 'user', content: JSON.stringify({ name }) }],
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
    const verdict = res.ok && typeof content == 'string' ? parseVerdict(content) : undefined
    if (!verdict) console.error('name moderation', res.status, JSON.stringify(answer?.error ?? content ?? null).slice(0, 300))
    return verdict
  } catch (e) {
    console.error('name moderation', (e as Error).message)
  }
}
