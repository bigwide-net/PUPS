import { decodeHTMLStrict as decodeHTML } from 'entities'

/**
 * Shares, quotes and links (Sharing and Linking): the links to feed items in a post's HTML, and what kind of card they
 * are in. A webmention to the owner's mention endpoint whose source links to the target this way is a share, quote or
 * link, not a reply; the server counts them in the items' `_shares` (Receiver.shares, pups-feeds' shareCounter()).
 */

export type ShareKind = 'share' | 'quote' | 'link'

/** A link with `data-feed-href` (Sharing and Linking "Links to feeds and feed items"), and the kind of the card it is in. */
export interface ShareLink {
  href: string
  kind: ShareKind
}

/**
 * What the built-in receiver needs from the server to count shares (Sharing and Linking "Share counts"), e.g.
 * pups-feeds' shareCounter().
 */
export interface ShareCounter {
  /**
   * Counts the share of `target` by `source`, or with `add` false removes it. `counted`: the source is counted, also if
   * it was already; `capped`: the post takes no more shares; `removed`: it was counted and isn't any more; `unknown`:
   * `target` is no post whose shares the server counts, or the source to remove wasn't counted.
   */
  count(target: string, source: string, add: boolean): Promise<'counted' | 'capped' | 'removed' | 'unknown'>
}

/** The elements that can be cards: `blockquote`, and `div` and `aside`, which readers accept too (Sharing and Linking "The patterns"). */
const CARD_ELEMENTS = ['blockquote', 'div', 'aside']
const TAG = /<!--[\s\S]*?-->|<(\/?)([a-zA-Z][\w-]*)((?:[^>"']|"[^"]*"|'[^']*')*)>/g
const ATTR = /([^\s=/"'>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+)))?/g

function attributes(s: string): Record<string, string> {
  const out: Record<string, string> = {}
  for (const m of s.matchAll(ATTR)) {
    const name = m[1]!.toLowerCase()
    if (!(name in out)) out[name] = decodeHTML(m[2] ?? m[3] ?? m[4] ?? '')
  }
  return out
}

/** The kind of a card element by its classes; undefined if it is no card (Sharing and Linking "The marker class"). */
function cardKind(cls: string | undefined): ShareKind | undefined {
  const c = (cls ?? '').split(/\s+/)
  if (!c.includes('sharing-card') || !c.includes('h-cite')) return
  return c.includes('u-repost-of') ? 'share' : c.includes('u-quotation-of') ? 'quote' : 'link'
}

/**
 * Every `a` with `data-feed-href` in a post's HTML, in document order, with the kind of the nearest card that encloses
 * it: `share` for `u-repost-of`, `quote` for `u-quotation-of`, `link` for a link card, a plain link, or one in an
 * `h-cite` without the marker `sharing-card`. A small tag scanner, enough for the patterns of Sharing and Linking.
 */
export function shareLinks(html: string): ShareLink[] {
  const out: ShareLink[] = []
  const open: { name: string; kind?: ShareKind }[] = []
  for (const m of html.matchAll(TAG)) {
    if (!m[2]) continue
    const name = m[2].toLowerCase()
    if (m[1]) {
      const i = open.map(e => e.name).lastIndexOf(name)
      if (i >= 0) open.length = i
    } else if (name == 'a') {
      const href = attributes(m[3]!)['data-feed-href']?.trim()
      if (href) out.push({ href, kind: open.findLast(e => e.kind)?.kind ?? 'link' })
    } else if (CARD_ELEMENTS.includes(name) && !m[3]!.trim().endsWith('/')) open.push({ name, kind: cardKind(attributes(m[3]!).class) })
  }
  return out
}

/** The kind of a post's links to `target`: a share or quote wins over a link (Sharing and Linking "Receiving"). Undefined without one. */
export function shareKind(links: ShareLink[], matches: (href: string) => boolean): ShareKind | undefined {
  const kinds = links.filter(l => matches(l.href)).map(l => l.kind)
  return kinds.includes('share') ? 'share' : kinds.includes('quote') ? 'quote' : kinds[0]
}
