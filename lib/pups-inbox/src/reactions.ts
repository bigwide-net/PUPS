import { commentContent, FEATURES } from './comment-html'
import type { Post } from './feeds'
import { visibleText } from './content'

/**
 * Reactions: the emoji a feed takes (`_submissions.policies.reactions`), and what a submission to such a feed
 * is: a reaction, the removal of one, or a comment. pups-php's lib/reactions.php is a port.
 */

/** Reactions "Few": readers show at most this many, and the server takes no more. */
export const MAX_REACTIONS = 20

const segmenter = new Intl.Segmenter(undefined, { granularity: 'grapheme' })

/** The user-perceived characters of a text (Unicode UAX #29 grapheme clusters). */
export const graphemes = (s: string) => [...segmenter.segment(s)].map(g => g.segment)

/** A reaction as compared (Reactions "Comparing emoji"): without variation selectors and skin tone modifiers. */
export const reactionKey = (s: string) => s.replace(/[︎️]|\uD83C[\uDFFB-\uDFFF]/g, '')

/**
 * The reactions of a `reactions` policy, in its order: each grapheme cluster one, whitespace ignored, and a repeated one
 * (also in another spelling) only once. Empty for a missing policy, a value that isn't a string, or an empty one.
 */
export function reactionList(policy: unknown): string[] {
  if (typeof policy != 'string') return []
  const seen = new Set<string>()
  const out: string[] = []
  for (const g of graphemes(policy)) {
    const key = reactionKey(g)
    if (!g.trim() || !key || seen.has(key)) continue
    seen.add(key)
    out.push(g)
    if (out.length >= MAX_REACTIONS) break
  }
  return out
}

/** The reaction of `list` that `text` is, spelled as in the policy; undefined if it is none of them. */
export const matchReaction = (text: string, list: string[]) => list.find(r => reactionKey(r) == reactionKey(text))

/**
 * What a submission to a feed with reactions is (Reactions "What makes a submission a reaction"), by the grapheme
 * clusters of its visible text (Comment HTML): none, a removal (also a comment that is only an image); one, a reaction
 * (`text`); more, a comment. A submission that isn't valid Comment HTML at all is a comment, whose check then says why.
 */
export function submissionKind(post: Pick<Post, 'html' | 'text' | 'markdown'>): { kind: 'removal' } | { kind: 'reaction'; text: string } | { kind: 'comment' } {
  const all = Object.fromEntries([...FEATURES, 'urlAutoLinking'].map(f => [f, true]))
  const c = commentContent(post, { ...all, minLength: 0, maxLength: Number.MAX_SAFE_INTEGER })
  if (!c.ok) return c.code == 'empty-content' ? { kind: 'removal' } : { kind: 'comment' }
  const text = visibleText(c.html)
  const g = graphemes(text)
  return !g.length ? { kind: 'removal' } : g.length == 1 ? { kind: 'reaction', text } : { kind: 'comment' }
}
