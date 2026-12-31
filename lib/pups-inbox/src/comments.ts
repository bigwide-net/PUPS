import { sanitizeText } from 'pups-ui'
import { visibleText } from './content'
import { replyRef } from './feeds'
import { type InboxItem, SOURCE_ABOUT } from './inbox'

/**
 * Publishing approved comments (PUPS Feeds "Publishing comments", Feed Submissions `republish: "full"` or `"summary"`):
 * the comment as it is republished, from its inbox item. The comment feeds themselves are the server's (pups-feeds
 * `commentFeeds()`), reached through `Receiver.commentFeeds`.
 */

/**
 * The comment feeds of the owner's kept feeds, by the URLs of the posts and comments that comments answer. Methods that
 * refuse throw errors with an HTTP `status` and a `code`, e.g. pups-feeds' FeedError.
 */
export interface CommentFeeds {
  /** Whether comments on `target` can be published: it is a post of a kept feed, or a comment published in one of its comment feeds. */
  isPublishable(target: string): Promise<boolean>
  /** Whether a URL is in a comment feed: comments on it would be replies to comments. */
  isCommentFeed(url: string): boolean
  /**
   * For a reply to the published comment `target`: its depth (2 for a reply to a comment on a post), the `_submissions`
   * of the post's feed, whether the post takes comments, and whether the comment was deleted, so that only a stub is left,
   * which takes no new replies. Undefined if the comment isn't published.
   */
  reply(target: string): Promise<{ depth: number; submissions?: Record<string, any>; open: boolean; deleted: boolean } | undefined>
  /** Whether `host` may not read, and therefore not comment on, `target`: its feed is restricted (Restricted Feeds) and doesn't list the host. */
  refuses(target: string, host: string): Promise<boolean>
  /** The restricted feed that a URL belongs to, if it does. */
  restricted(url: string): Promise<string | undefined>
  /** Whether the members' comments on `target` are published without review (Restricted Feeds `autoApprove`). `refuses` tells who is a member. */
  autoApproves(target: string): Promise<boolean>
  /** The title and URL of the post that `target`, a post or a comment in its thread, belongs to. */
  post(target: string): Promise<{ title?: string; url?: string } | undefined>
  /** The comment `id` as published in answer to `target`, and its address. */
  published(target: string, id: string): Promise<{ item: Record<string, any>; address: string } | undefined>
  /**
   * Publishes or replaces a comment in answer to `target`, under the feed's lock; returns its address. `build` makes the
   * comment for the feed's current `republish`; a feed that doesn't publish comments (this deep) anymore is refused.
   */
  publish(target: string, build: (republish: 'full' | 'summary') => Record<string, any>): Promise<string>
  /** The item that `target` names: a post of a kept feed, or a published comment. */
  item(target: string): Promise<Record<string, any> | undefined>
  /**
   * Deletes a published comment from those on `target`. One with replies leaves a stub (isDeletedComment()), and the replies
   * stay. Returns the comment as it was, with its address; undefined if it wasn't there or was deleted already.
   */
  unpublish(target: string, id: string): Promise<{ item: Record<string, any>; address: string } | undefined>
  /**
   * Sets the reaction of `account` (a host) to `target`, a post or a published comment, as submitted in `source`, or
   * removes it without `reaction`, and writes the item's counts in the order of `order` (Reactions). Refuses a `target`
   * that doesn't exist (anymore).
   */
  react(target: string, account: string, reaction: string | undefined, source: string, order: string[]): Promise<void>
  /** Removes the reaction to `target` that came from `source`, if it is still its account's. Returns whether there was one. */
  unreact(target: string, source: string, order: string[]): Promise<boolean>
}

/** Whether a published item is the stub of a deleted comment, which stays while the comment has replies. */
export const isDeletedComment = (item: Record<string, any> | undefined) => item?._pups?.deleted == true

/** Feed Submissions, whose `_commenting` carries `notifyReplies`. */
export const COMMENTING_ABOUT = 'https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md'
/** The values of Feed Submissions `republish` under which approved comments are published. */
export const PUBLISHING = ['full', 'summary']
/** An abstract (`republish: "summary"`) has at most this many characters. */
const SUMMARY_CHARS = 150

/** An error with an HTTP status, as CommentFeeds throws them. */
export const refusal = (e: unknown): { status: number; code: string; message: string } | undefined =>
  e instanceof Error && typeof (e as any).status == 'number'
    ? { status: (e as any).status, code: typeof (e as any).code == 'string' ? (e as any).code : 'conflict', message: e.message } : undefined

/**
 * The comment as republished (Feed Submissions "What is republished"), from its inbox item: the title, the content as
 * the inbox keeps it (Comment HTML) and the Markdown it came from, the author's name, link and verified account, its
 * date, `_source.inReplyTo`, and `_commenting.notifyReplies` if its author opted out of reply mentions. Its id is the
 * guid of the submission. With `republish: "summary"` (`mode`, by default what the author agreed to), the content is an
 * abstract: the plain text, cut off after 150 characters, as `content_text`; `url` links to the full text. The server
 * that publishes it adds the title of the feed to `inReplyTo` (pups-feeds' publishComment()).
 */
export function commentItem(item: InboxItem, mode?: string): Record<string, any> {
  const all = String(item.content_html ?? '')
  const cut = all.indexOf('<p class="without-extension-actions">')
  const html = cut < 0 ? all : all.slice(0, cut)
  const summary = (mode ?? item._pups?.republish ?? 'full') == 'summary'
  const account = item._source?.accounts?.socialspec
  const markdown = summary ? undefined : item._source?.markdown
  return JSON.parse(JSON.stringify({
    id: item.id,
    url: item.url,
    title: item.title,
    content_html: summary ? undefined : html,
    content_text: summary ? sanitizeText(visibleText(html), SUMMARY_CHARS) ?? '' : undefined,
    date_published: item._inbox?.postDate ?? item.date_published,
    authors: item.authors,
    _source: { about: SOURCE_ABOUT, inReplyTo: item._inbox?.target, ...account && { accounts: { socialspec: account } }, ...markdown != undefined && { markdown } },
    ...item._commenting?.notifyReplies === false && { _commenting: { about: COMMENTING_ABOUT, notifyReplies: false } },
  }))
}

/** A JSON value with the keys of every object sorted, for comparing comments. */
const canonical = (v: unknown): string => {
  const sort = (v: unknown): unknown => Array.isArray(v) ? v.map(sort)
    : v && typeof v == 'object' ? Object.fromEntries(Object.keys(v).sort().map(k => [k, sort((v as any)[k])])) : v
  return JSON.stringify(sort(v))
}

/**
 * Whether a comment as it would be republished from `item` is the published one, apart from its dates, replies and reactions, and
 * with `exceptNotify` also apart from `notifyReplies`.
 */
export function isSameComment(item: InboxItem, published: Record<string, any>, exceptNotify = false): boolean {
  const strip = (c: Record<string, any>) => {
    const { date_published: _p, date_modified: _m, _commenting, _reactions: _r, ...rest } = JSON.parse(JSON.stringify(c))
    if (!exceptNotify && _commenting != undefined) rest._commenting = _commenting
    if (rest._source) {
      delete rest._source.comments
      // The server adds the feed and its title to the target when it publishes (pups-feeds' publishComment()).
      if (rest._source.inReplyTo != undefined) rest._source.inReplyTo = replyRef(rest._source.inReplyTo)
      if (Object.keys(rest._source).every(k => k == 'about')) delete rest._source
    }
    return canonical(rest)
  }
  return strip(commentItem(item)) == strip(published)
}
