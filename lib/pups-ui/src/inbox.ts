import { alert, escapeHtml as h, page, status } from './html'
import { visible } from './sanitize'

/**
 * Pages of the built-in receiver (pups-inbox): the confirmation pages that the Dismiss, Publish Comment and Reject Comment
 * links of an inbox item open (fallback, Feed Actions), the inbox section and auto-moderation (owner.ts puts them on
 * its pages).
 */

export const INBOX_PATH = '/pups/private/inbox.json'

export interface DismissItem {
  id: string
  key: string
  what: 'comment' | 'reply' | 'mention'
  author?: string
  account?: string
  source: string
  title?: string
  /** Plain text. */
  excerpt: string
  /** What the button does: Dismiss (the default), Publish Comment, or Reject Comment (of a comment that was published without review). */
  action?: 'dismiss' | 'approve' | 'reject'
}

/** The page with the Dismiss, Publish Comment or Reject Comment button. Following the link alone does nothing. */
export function dismissConfirmPage(site: string, i: DismissItem): Response {
  const [verb, question] = i.action == 'approve' ? ['Publish Comment', `Publish this ${i.what}?`]
    : i.action == 'reject' ? ['Reject Comment', `Reject this ${i.what}?`] : ['Dismiss', `Dismiss this ${i.what}?`]
  return page(question, `<h1>${h(question)}</h1>
${i.action == 'reject' ? `<p>It was published without your review. Rejecting removes it, and the replies to it, from your site, and tells its author that you rejected it.</p>\n` : ''}<p>${i.author ? `From <strong>${h(visible(i.author))}</strong>${i.account ? ` (${h(visible(i.account))})` : ''}, ` : ''}source <code>${h(visible(i.source))}</code></p>
${i.title ? `<p><strong>${h(visible(i.title))}</strong></p>` : ''}
<blockquote>${h(i.excerpt)}</blockquote>
<form method="post">
<input type="hidden" name="id" value="${h(i.id)}">
<input type="hidden" name="key" value="${h(i.key)}">
<p><button type="submit">${verb}</button></p>
</form>`, { site })
}

export const dismissedPage = (site: string, message: string, title = 'Dismissed') => page(title, `<h1>${title}</h1>\n${status(message)}`, { site })

/** After Publish Comment: the comment is published at `url`. */
export const approvedPage = (site: string, url: string) =>
  page('Comment published', `<h1>Comment published</h1>\n${status('The comment is published.')}\n<p><a href="${h(url)}">${h(visible(url))}</a></p>`, { site })

/** After Reject Comment; `removed` says whether the comment was still published. */
export const rejectedPage = (site: string, removed: boolean) =>
  page('Comment rejected', `<h1>Comment rejected</h1>\n${status(removed ? 'The comment was removed from your site.' : 'The comment was not published anymore.')}`, { site })

/** What the receiver has put into the inbox. */
export interface InboxSummary {
  ownerHost: string
  mentionsOn: boolean
  commentsOn: boolean
  mentions: number
  comments: number
  /** Webmentions still waiting to be checked. */
  queued: number
  maxItems: number
  maxPerHost: number
  /** Another system writes the inbox. */
  error?: string
}

/** The settings of auto-moderation (pups-inbox's moderation.ts) on the comments page. */
export interface ModerationView {
  enabled: boolean
  /** The last four characters of the stored API key, if there is one. */
  keyEnding?: string
  endpoint: string
  model: string
  /** Numbers, or what a refused form said. */
  threshold: number | string
  minThreshold: number
  criteria: string
  criteriaChars: number
  dailyTokens: number | string
  maxDailyTokens: number
  /** Whether the comments that are published without review go into the inbox. */
  notify: boolean
  /** Whether the model may rate comments that were sent encrypted (Encrypted Submissions). */
  encrypted: boolean
  /** Tokens used today (UTC). */
  usedToday: number
}

/** The auto-moderation section, inside the form of the comments page. */
export function moderationSection(o: ModerationView): string {
  const key = o.keyEnding == undefined ? 'e.g. sk-or-v1-…' : `Stored, ending in …${o.keyEnding}. Leave empty to keep it.`
  return `<section aria-labelledby="moderation-heading">
<h2 id="moderation-heading">Auto-moderation</h2>
<p>Comments wait in your inbox until you publish them. With auto-moderation, a language model rates each comment first, and publishes those that are likely acceptable at once.
You find all others in your inbox as before, with the rating, and, unless you turn it off, the published ones too, where you can reject them. The model checks for spam, scams, illegal and adult content, abuse and personal data, and for your own criteria.
The comments are sent to the API below, which usually charges for it. If it can't be reached, the comments go into your inbox.</p>
<p>Comments by the members of a feed that only some can read are published at once, without a rating, unless the feed asks for your approval.</p>
<label><input type="checkbox" name="moderation_enabled" value="1"${o.enabled ? ' checked' : ''}> Moderate comments automatically</label>
<label><input type="checkbox" name="moderation_notify" value="1"${o.notify ? ' checked' : ''}> Show comments published without my approval in my inbox, so that I can reject them</label>
<label><input type="checkbox" name="moderation_encrypted" value="1"${o.encrypted ? ' checked' : ''}> Send comments that arrived encrypted to the API too. Without this, they wait in your inbox</label>
<label>API key
<input type="password" name="moderation_key" autocomplete="off" spellcheck="false" placeholder="${h(key)}">
<small>Create a new key for this domain only, with a low spending limit (on OpenRouter: a credit limit for the key). It is stored on this server; should it ever leak, it can't cost you much, and you can revoke it without affecting anything else.</small></label>
${o.keyEnding == undefined ? '' : '<label><input type="checkbox" name="moderation_forget_key" value="1"> Forget the stored key</label>\n'}<label>API endpoint, OpenAI-compatible
<input type="url" name="moderation_endpoint" value="${h(o.endpoint)}"></label>
<label>Model
<input type="text" name="moderation_model" spellcheck="false" value="${h(o.model)}"></label>
<label>Publish at once if at least this likely acceptable, in percent
<input type="number" name="moderation_threshold" min="${o.minThreshold}" max="100" step="1" value="${h(String(o.threshold))}"></label>
<label>At most this many thousand tokens per day
<input type="number" name="moderation_daily_tokens" min="1" max="${o.maxDailyTokens}" step="1" value="${h(String(o.dailyTokens))}">
<small>Used today (UTC): ${o.usedToday.toLocaleString('en-US')} tokens. When they are used up, comments wait in your inbox until the next day.</small></label>
<label>Your criteria (optional)
<textarea name="moderation_criteria" rows="5" maxlength="${o.criteriaChars}" placeholder="e.g. Only comments in English or German. No election campaigning. Links to shops are fine.">${h(o.criteria)}</textarea></label>
</section>`
}

/** The inbox section of the apps and comments pages: the owner reads the inbox in their feed reader (PUPS Inbox). */
export function inboxSection(o: InboxSummary): string {
  const counts = [o.mentionsOn ? `${o.mentions} mentions and replies` : '', o.commentsOn ? `${o.comments} comments waiting for you` : '']
    .filter(Boolean).join(', ')
  const state = o.error ? alert(o.error)
    : `<p>${counts} (at most ${o.maxItems} items, ${o.maxPerHost} per site).${o.mentionsOn && o.queued ? ` ${o.queued} webmentions are still being checked.` : ''}</p>`
  const what = [o.mentionsOn ? `mentions of <strong>@${h(o.ownerHost)}</strong>` : '', o.commentsOn ? 'comments on your feeds' : ''].filter(Boolean).join(' and ')
  return `<section aria-labelledby="inbox-heading">
<h2 id="inbox-heading">Inbox</h2>
<p>This server receives ${what} and puts them into your private inbox, <code>${INBOX_PATH}</code>.
Your feed reader shows it, if it supports inboxes and you allow it to read non-public content.</p>
${state}
</section>`
}

/**
 * The sites whose forwarded mentions the owner accepts (Mentions "Forwarded mentions"): a JSON array of host names,
 * which the receiver reads (PUPS "Built-in receiver"). A missing file is an empty list.
 */
export const MENTION_SENDERS_PATH = '/pups/private/mention-senders.json'
export const MAX_SENDERS = 100

/**
 * Why a list of senders can't be stored, or undefined if it can: an array of at most MAX_SENDERS distinct host names.
 * `isHost` is pups-inbox's isSenderHost (lowercase ASCII, no port).
 */
export const sendersError = (v: unknown, isHost: (s: unknown) => boolean) =>
  !Array.isArray(v) || !v.every(isHost) ? `${MENTION_SENDERS_PATH} must be a JSON array of host names in lowercase ASCII, without ports`
    : v.length > MAX_SENDERS ? `${MENTION_SENDERS_PATH} may have at most ${MAX_SENDERS} host names`
    : new Set(v).size != v.length ? `${MENTION_SENDERS_PATH} must not have a host name twice` : undefined

/** The hosts in the stored list of senders; nothing if it is missing or isn't a JSON array. */
export function parseSenders(text: string | undefined): string[] {
  try {
    const v = text == undefined ? [] : JSON.parse(text)
    return Array.isArray(v) ? v.filter(x => typeof x == 'string') : []
  } catch {
    return []
  }
}

/** A host as the owner typed or pasted it: trimmed and lowercase, the host of a pasted `https://host/` URL. Still to be checked. */
export function senderHost(input: string): string {
  const s = input.trim()
  try {
    if (/^https?:\/\//i.test(s)) return new URL(s).host
  } catch {}
  return s.toLowerCase()
}

/** The allowed senders, inside the form of the mentions page: the list with Remove buttons, and a field to add one. */
export function sendersSection(o: { senders: string[]; host?: string }): string {
  const list = o.senders.length ? `<table>
<thead><tr><th scope="col">Site</th><th scope="col">Actions</th></tr></thead>
<tbody>
${o.senders.map(host => `<tr>
<td><code>${h(visible(host))}</code></td>
<td><button type="submit" name="remove_sender" value="${h(host)}">Remove</button></td>
</tr>`).join('\n')}
</tbody>
</table>` : '<p>No site may forward mentions to you.</p>'
  return `<section aria-labelledby="senders-heading">
<h2 id="senders-heading">Allowed senders</h2>
<p>The sites in this list, such as the Masthead of your organization, may forward mentions of their domain to you, and they go into your inbox.
Mentions forwarded by any other site are refused. The list is stored in <code>${MENTION_SENDERS_PATH}</code>.</p>
<label>Add a site
<input type="text" name="sender" spellcheck="false" autocapitalize="off" placeholder="e.g. acme.example.org" value="${h(o.host ?? '')}">
<small>Its host name, or the address of its homepage.</small></label>
<p><button type="submit" name="add_sender" value="1">Add</button></p>
${list}
</section>`
}
