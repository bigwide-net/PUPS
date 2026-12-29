import type { CommentFeedOptions } from './comments'
import { archiveOwner, isFeedPath, isKept, itemId, itemIndex, type JsonObject, KeptFeed, parseJsonFeed } from './kept'

/**
 * Share counts (Sharing and Linking "Share counts"): which sources shared, quoted or linked to the posts of a kept
 * feed, as the built-in receiver (pups-inbox) verified them, and the counts that the items carry in `_shares`. Unlike
 * comments and reactions, this works for every kept feed of the owner, whatever its `_submissions`: the notifications
 * go to the owner's mention endpoint, not to a feed's.
 *
 * Every post that was shared has one record, a JSON file in the owner's private area:
 * `/pups/private/shares/<feed path without .json>/<index>.json`, e.g. /pups/private/shares/feed/47.json. It holds the
 * sources, once each, and `capped` once SHARE_LIMIT of them were counted (Feed Submissions "Capped counts"). From then
 * on the post takes no more shares and shows `"100+"`, also when sources are removed later. The feeds publish only the
 * counts.
 */

export const SHARES_DIR = '/pups/private/shares'
/** The count at which the server stops counting a post's shares. */
export const SHARE_LIMIT = 100

/** A count as `_shares` carries it: exact below the limit, `"100+"` from then on. */
export type ShareCount = number | `${typeof SHARE_LIMIT}+`

/** The sources that shared a post, and whether it reached the limit. */
export interface ShareRecord {
  sources: string[]
  capped?: true
}

/** What counting a share did: see shareCounter(). */
export type ShareResult = 'counted' | 'capped' | 'removed' | 'unknown'

const isObject = (v: unknown): v is Record<string, any> => typeof v == 'object' && v != null && !Array.isArray(v)

/** The record of the post `index` of the feed file `feedPath`. */
export const sharesPath = (feedPath: string, index: number) => `${SHARES_DIR}${feedPath.slice(0, -5)}/${index}.json`

/** A stored record; an empty one if there is none, or it can't be read. */
export function parseShares(text: string | undefined): ShareRecord {
  let doc: unknown
  try {
    doc = text == undefined ? undefined : JSON.parse(text)
  } catch {}
  if (!isObject(doc)) return { sources: [] }
  const sources = Array.isArray(doc.sources) ? [...new Set(doc.sources.filter((s: unknown) => typeof s == 'string' && s) as string[])] : []
  return { sources, ...(doc.capped === true || sources.length >= SHARE_LIMIT) && { capped: true } }
}

/** The record as written, or undefined if it holds nothing any more (then the file goes). */
export const sharesText = (record: ShareRecord) =>
  record.sources.length || record.capped ? JSON.stringify({ sources: record.sources, ...record.capped && { capped: true } }, null, 4) : undefined

/** The count of a record for `_shares`, undefined for none. */
export const shareCount = (record: ShareRecord): ShareCount | undefined => record.capped ? `${SHARE_LIMIT}+` : record.sources.length || undefined

/** Sets or removes an item's `_shares`. */
export function setShares(item: JsonObject, shares: JsonObject | undefined) {
  if (shares) item._shares = shares
  else delete item._shares
}

/** What counting shares needs from the server: the kept feeds, their lock, and writing. */
export type ShareCounterOptions = Pick<CommentFeedOptions, 'host' | 'wellKnown' | 'ownerPath' | 'withLock' | 'write'>

/**
 * The share counts of a server's kept feeds, by the item addresses of their posts: what the built-in receiver
 * (pups-inbox) needs to count verified shares, quotes and links (Sharing and Linking "Share counts").
 */
export function shareCounter(o: ShareCounterOptions) {
  /** The feed file and the id of a post that `target` (feed or archive URL + `#id`) may name. */
  const locate = (target: string) => {
    const i = target.indexOf('#')
    let id: string | undefined
    try {
      id = i < 0 ? undefined : decodeURIComponent(target.slice(i + 1)) || undefined
    } catch {}
    const path = id == undefined ? undefined : o.ownerPath(target.slice(0, i))
    const feedPath = path == undefined ? undefined : isFeedPath(path, o.wellKnown) ? path : archiveOwner(path, o.wellKnown)
    return feedPath ? { feedPath, id: id! } : undefined
  }
  /** The kept feed and the post that `target` names, and the path of its record. */
  const open = async (target: string) => {
    const at = locate(target)
    const stored = at && parseJsonFeed(await o.host.read(at.feedPath))
    if (!at || !isKept(stored)) return
    const feed = await KeptFeed.open(o.host, at.feedPath, stored)
    const found = await feed.get(at.id)
    const index = found && itemIndex(found.item)
    return index == undefined ? undefined : { feed, id: itemId(found!.item)!, path: sharesPath(at.feedPath, index) }
  }
  return {
    /**
     * Counts the share of `target` by `source`, or with `add` false removes it. Under the feed's lock. `counted`: the
     * source is counted now, also if it was already; `capped`: the post reached SHARE_LIMIT and takes no new sources;
     * `removed`: the source was counted and isn't any more; `unknown`: `target` is no post of a kept feed, or a source to
     * remove wasn't counted.
     */
    count: (target: string, source: string, add: boolean): Promise<ShareResult> => {
      const feedPath = locate(target)?.feedPath
      return feedPath ? o.withLock(feedPath, async () => {
        const p = await open(target)
        if (!p) return 'unknown'
        const record = parseShares(await o.host.read(p.path))
        const known = record.sources.includes(source)
        if (add && known) return 'counted'
        if (!add && !known) return 'unknown'
        if (add && record.capped) return 'capped'
        if (add) record.sources.push(source)
        else record.sources = record.sources.filter(s => s != source)
        // Capping is for good: the count stays "100+" when sources go.
        if (record.sources.length >= SHARE_LIMIT) record.capped = true
        await p.feed.setShareCounts(p.id, shareCount(record))
        const c = await p.feed.commit()
        const text = sharesText(record)
        // The record first: the counts follow from it.
        await o.write({
          ...c, files: [...text == undefined ? [] : [{ path: p.path, text }], ...c.files], deletes: [...text == undefined ? [p.path] : [], ...c.deletes],
        })
        return add ? 'counted' : 'removed'
      }) : Promise.resolve('unknown')
    },
  }
}

export type ShareCounter = ReturnType<typeof shareCounter>
