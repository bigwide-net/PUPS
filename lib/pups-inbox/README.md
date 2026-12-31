# pups-inbox

The built-in **receiver** of the Personal Upload Server: it takes what other sites send the owner (mentions and comments) and puts it into the owner's **inbox**, a private JSON Feed at `/pups/private/inbox.json` ([PUPS Inbox](https://github.com/bigwide-net/RFCs/blob/main/PUPS/PUPS-Inbox.md)) that the owner's feed reader shows. It is a port of the receiver in pups-php (`handler/mentions.php`, `handler/inbox.php`, `lib/inbox.php`, `lib/feeds.php`, `lib/content.php`), so that all servers behave the same.

## What it does

- **[Mentions](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Mentions.md)**: webmentions at `/pups/mention`, answered with `202` and checked later. A post lands in the inbox if it names `@ownerdomain` in its visible text, or replies to one of the owner's items (also in archives, and items a group republished for the owner).
- **Comments** ([Feed Submissions](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md)) on the owner's feeds that name `/pups/comments` in `_submissions.url`: `201` with a status page (`/pups/comments/status/s-…`, 24 hours), checked against the feed's policy and put into the inbox. With `republish: "full"` or `"summary"` in a kept feed, the item has a **Publish Comment** action that publishes the comment in the post's comment feed (`/feed/comments/<index>.json`, through `Receiver.commentFeeds`); the status page says `pending` (30 days) until then. Replies to published comments, as deep as the policy's `maxDepth` allows (at most 10), go into the comment feed of the comment they answer (`/feed/comments/<index>/<comment id>.json`); `commentLimit` counts all levels. With `republish: "no"`, comments are never published. Edits and deletes as the policy allows, always or for a number of minutes after publication (`allowEdit: 15`), also of published comments; an edit of a published comment waits for approval again, a deleted comment with replies becomes a stub ("This comment was deleted."), so that they stay. The owner's own comments (author feed on the owner's host or server) are published at once and never go into the inbox. The content must follow [Comment HTML](https://github.com/bigwide-net/RFCs/blob/main/HTML/Comment-HTML.md) with the features the policy turns on (`comment-html.ts`: Markdown rendered with markdown-it, then a strict tokenizer); a comment that breaks a rule is rejected with the reason, and the inbox and comment feed get the normalized HTML and the Markdown (`_source.markdown`). pups-php's `commenthtml.php` and `markdown.php` are a port, checked against `test/comment-html-cases.json` and `test/markdown-cases.json`.
- **Reactions** ([Reactions](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md#reactions), `reactions.ts`) in kept feeds whose `_submissions.policies.reactions` lists emoji (each grapheme cluster one, at most 20): a submission whose visible text is one emoji of the list (compared without variation selectors and skin tones) sets its account's reaction to the post or published comment, an empty one removes it, a longer one is a comment, checked with a `minLength` of at least 2. Reactions need a socialspec account on the host of the author feed, one per account, and never go into the inbox: `Receiver.commentFeeds.react()` keeps who gave which in a private record and the counts in the item's `_reactions`; the status page says `{status: "success", reaction}`. Deleting the item removes its reaction while it is the current one. A feed may take reactions without comments. Elsewhere (feeds this server doesn't write) one-emoji submissions stay comments. pups-php's `lib/reactions.php` is a port.
- **Shares, quotes and links** ([Sharing and Linking](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Sharing-and-Linking.md), `shares.ts`): a mention whose target is an item address of the owner, and whose source links to it with `data-feed-href` (`shareLinks()`, `Post.feedLinks`), goes into the inbox with `_inbox.type` `share`, `quote` or `link`, by the card around the link (`sharing-card h-cite` with `u-repost-of`, `u-quotation-of`, or neither; a plain link is a link; a share or quote wins). Only without such a link is it checked as a reply. `Receiver.shares` (pups-feeds' `shareCounter()`) counts each source once in the post's `_shares`, and removes it when the source is gone or no longer links to the post. At 100 sources the post is capped: it shows `"100+"` for good, and new shares of it are dropped when processed: they are neither counted nor delivered to the inbox. Removals of counted sources still go through.
- **Encrypted comments** ([Encrypted Submissions](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Encrypted-Submissions.md), `src/encrypted.ts`): `commentEndpoint` takes the key as `source_key` and keeps it in the job (`Job.sourceKey`), which is deleted once the comment is checked; it is never logged. The status page quotes nothing from the comment, the inbox item doesn't link to its source, and auto-moderation gets it only if the owner allows it (`ModerationSettings.encrypted`). Without the right key, nothing changes.
- **Comments on [restricted feeds](https://github.com/bigwide-net/RFCs/blob/main/Identity-and-Access/Restricted-Feeds.md)**: only from members, and published at once, without approval or rating, unless the feed has `"autoApprove": false` (`CommentFeeds.autoApproves`). The owner sees them in the inbox, with *Reject Comment*, unless they turned that off.
- **Auto-moderation**, off by default. `Receiver.moderation` (moderation.ts) keeps the settings that the owner enters on the comments page (pups-ui's `commentsPage`): the API key of an OpenAI-compatible chat API (OpenRouter by default, model `openai/gpt-5.4-nano`; both can be changed), your own criteria, a threshold (90 % by default) and a daily limit of tokens in thousands (500 by default, at most 10,000). A model then rates each comment against general rules (spam, scams, illegal and adult content, abuse, personal data) and your criteria; comments rated at least as likely acceptable as the threshold are published at once, all others wait in your inbox with the rating. The published ones are in your inbox too, as replies with the rating and a *Reject Comment* button, which removes the comment from your site after asking, or leaves a stub if it has replies (*Dismiss* only removes it from the inbox); you can turn that off. Encrypted comments are sent to the model only if you check that on the page; otherwise they wait for you. If the API fails or the day's tokens are used up, comments simply wait in your inbox.
- **Sending mentions** (Mentions, `sender.ts`) for the comments it publishes: a reply mention to the author of the item a comment answers, unless that item has Feed Submissions `_commenting.notifyReplies: false`, and a mention by name to every other handle, at most 20, never to the comment's author or the owner. A comment's `notifyReplies: false` is republished, and changing it alone is accepted without `allowEdit` or approval. Approved edits and deletes send the mentions again. The mentions are `send` jobs in `Receiver.queue` (keys `out.…`, at most 200), sent by `processQueue`; endpoints from `host-meta.json` are remembered for an hour in `Receiver.statuses`, and deliveries that fail with a network error, `5xx` or `429` are retried for about a day. pups-php's `lib/sender.php` is a port.
- **Fetching posts** safely: JSON Feed, RSS and HTML pages with h-entry; 1 MB, 10 s, 3 redirects, never the server's own endpoints.
- **Dismiss**, **Publish Comment** and **Reject Comment**: feed actions (`/pups/inbox/action`, `do=approve`, `do=reject`, with a key derived from the server secret; Reject has a `confirm`) and Fallback HTML pages that ask first (`/pups/inbox/dismiss`, `/pups/inbox/approve`, `/pups/inbox/reject`). Dismissing a comment that could be approved rejects it (`moderation-rejected`); rejecting one that was published without review removes it, or leaves a stub if it has replies, and says `moderation-rejected` too.
- **Limits** as in PHP: 100 items, 10 per host; mentions are dropped after 30 days or to make room, comments never. At most 100 webmentions wait, 5 per host (`429`).

## Used by

| | How |
| --- | --- |
| [pups-cloudflare](../../pups-cloudflare) | Inbox in R2 with conditional writes; queue and status pages in the Durable Object; the queue checked with `ctx.waitUntil()`. |
| [pups-bunny](../../pups-bunny) | Inbox, queue and status pages as files in Bunny Storage; a DNS check before each fetch; the queue checked with `Bunny.v1.waitUntil()`. |
| [id-server](../../id-server) | One receiver per id (`<name>.downread.net`), in its Durable Object; mentions only. Also uses `commentContent` for its users' posts, and `mentionEndpointOf` and `feedSubmissions` to deliver them. |

[pups-php](../../pups-php) has its own implementation, which this package follows. The pages come from [pups-ui](../pups-ui).

## Use

The package does no I/O of its own. A server passes in a `Receiver` (`src/receiver.ts`):

| Part | What the server provides |
| --- | --- |
| `inbox: InboxStore` | `read()` the inbox with a version, and `write(text, version)` only if it is unchanged (false otherwise; the package retries). |
| `feeds: FeedSource` | The storage path of a URL the server serves itself (`ownerPath`), reading such a file, `fetch`, and optionally `checkUrl` (SSRF check). |
| `commentFeeds?: CommentFeeds` | The comment feeds of the owner's kept feeds, usually pups-feeds' `commentFeeds()` with the server's lock and writes. Without it, comments are never published. |
| `queue: JobQueue` | The webmentions waiting to be checked, and the mentions waiting to be sent: get, put, delete, count by key prefix, the oldest (by `receivedAt`, or by the time of writing). |
| `statuses: StatusStore` | The comment status pages, with their expiry; also the remembered mention endpoints of other domains (`d-…`). |
| `delivery?: MentionDelivery` | Where verified mentions, replies, shares, quotes and links go: `deliver(mention)` and `withdraw(id)` when one no longer verifies. Default: `inboxDelivery(r)`, the inbox. A server without an inbox, such as one that forwards mentions, passes its own. Comments always go into the inbox. |
| `ownsFeed?(feed)` | Whether a feed on another host is the owner's, e.g. because the owner's `host-meta.json` lists it (Site Profiles). Replies to its items then count as replies to the owner. Feeds on the owner's host and those in `ownerPath` always count. |
| the rest | The owner's origin and host, the switches, `inboxKey(secret)`, a clock, a logger. |

Then route requests to `mentionEndpoint`, `commentEndpoint`, `commentStatusEndpoint`, `inboxActionEndpoint` and `dismissPage`, and run `processQueue(r, { maxJobs })` after the response, also after *Publish Comment* and *Reject Comment*, which queue mentions. `inboxSummary(r)` gives the numbers for the apps and comments pages, `moderationView` and `saveModeration` show and save the settings of auto-moderation.

```json
"dependencies": { "pups-inbox": "file:../lib/pups-inbox" }
```

## Development

```
npm install
npm test           # the PHP receiver's tests, ported: a fake network and in-memory storage
npm run typecheck
```

A change here is a change to pups-php's behaviour too: keep the two in step, and run the tests of both TypeScript servers.
