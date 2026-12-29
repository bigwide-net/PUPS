import type { JsonObject } from './kept'

/**
 * Reactions: which account gave which reaction to the posts of a kept feed and to the comments on them, kept
 * by the server where nothing serves it, and the counts that the items carry in `_reactions`. A port of pups-php's
 * lib/reactions.php.
 *
 * Every post that has reactions, to itself or to its comments, has one record, a JSON file in the owner's private area:
 * `/pups/private/reactions/<feed path without .json>/<index>.json`, e.g. /pups/private/reactions/feed/47.json. It holds
 * the reactions to the post and to each comment, by account (the host of the socialspec account), each with the
 * submission it came from, so that deleting that submission removes it. The feeds publish only the counts.
 */

export const REACTIONS_SPEC = 'https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md#reactions'
export const REACTIONS_DIR = '/pups/private/reactions'

/** An account's reaction: the emoji as the policy spells it, and the submission it came from. */
export interface Reaction {
  reaction: string
  source: string
}

/** The reactions to one item, by account. */
export type Reactions = Record<string, Reaction>

/** The reactions to a post (`post`) and to its comments, by comment id. */
export interface ReactionRecord {
  post?: Reactions
  comments?: Record<string, Reactions>
}

const isObject = (v: unknown): v is Record<string, any> => typeof v == 'object' && v != null && !Array.isArray(v)

/** The record of the post `index` of the feed file `feedPath`. */
export const reactionsPath = (feedPath: string, index: number) => `${REACTIONS_DIR}${feedPath.slice(0, -5)}/${index}.json`

/** The reactions of an item, as stored: only entries with a reaction and a source. */
function entries(v: unknown): Reactions {
  const out: Reactions = {}
  if (isObject(v))
    for (const [account, r] of Object.entries(v))
      if (isObject(r) && typeof r.reaction == 'string' && r.reaction && typeof r.source == 'string') out[account] = { reaction: r.reaction, source: r.source }
  return out
}

/** A stored record; an empty one if there is none, or it can't be read. */
export function parseReactions(text: string | undefined): ReactionRecord {
  let doc: unknown
  try {
    doc = text == undefined ? undefined : JSON.parse(text)
  } catch {}
  if (!isObject(doc)) return {}
  const comments: Record<string, Reactions> = {}
  if (isObject(doc.comments))
    for (const [id, v] of Object.entries(doc.comments)) {
      const e = entries(v)
      if (Object.keys(e).length) comments[id] = e
    }
  const post = entries(doc.post)
  return { ...Object.keys(post).length && { post }, ...Object.keys(comments).length && { comments } }
}

/** The record as written, or undefined if it holds no reactions any more (then the file goes). */
export function reactionsText(record: ReactionRecord): string | undefined {
  const comments = Object.fromEntries(Object.entries(record.comments ?? {}).filter(([, e]) => Object.keys(e).length))
  const post = record.post && Object.keys(record.post).length ? record.post : undefined
  if (!post && !Object.keys(comments).length) return
  return JSON.stringify({ about: REACTIONS_SPEC, ...post && { post }, ...Object.keys(comments).length && { comments } }, null, 4)
}

/**
 * The counts of an item's reactions for `_reactions` (Reactions "Reaction counts"): the emoji of `order`, the policy's,
 * in its order, then those that the policy no longer lists, in the order they first appear. Undefined if there are
 * none.
 */
export function countReactions(e: Reactions, order: string[]): JsonObject | undefined {
  const counts = new Map<string, number>()
  for (const { reaction } of Object.values(e)) counts.set(reaction, (counts.get(reaction) ?? 0) + 1)
  if (!counts.size) return
  const out: JsonObject = {}
  for (const emoji of order) if (counts.has(emoji)) out[emoji] = counts.get(emoji)!
  for (const [emoji, n] of counts) if (!(emoji in out)) out[emoji] = n
  return out
}

/** Sets or removes an item's `_reactions`. */
export function setReactions(item: JsonObject, counts: JsonObject | undefined) {
  if (counts) item._reactions = counts
  else delete item._reactions
}
