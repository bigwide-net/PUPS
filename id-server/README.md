# id-server

Minimal ids for Downread users: `<name>.downread.net`. A Downread user can comment and post on other sites with it, such as feedboard groups (rssmention), and receives notifications in an inbox. An id has a display name and a short description, nothing more: no profile, no public feed, no pages.

Only the Downread backend talks to id-server, through an internal REST API with a secret token. The public side is the part other sites see:
- each post, a stand-alone JSON Feed online for 6 hours;
- `host-meta.json`, which names the webmention endpoint;
- the webmention endpoint itself;
- the inbox actions.

> **Experimental**, like the rest of this repository. The API may change.

## How it works

```
downread.net/api/v1/*  ── internal REST API (Bearer token) ── Downread backend
*.downread.net/*       ── public: host-meta.json, /posts/<id>, /pups/mention, /pups/inbox/*
        │
   Worker (src/index.ts, src/routes.ts)
        ├── D1 "id-directory": names ↔ Downread userIds (src/directory.ts; only the API reads it)
        └── Durable Object IdUser, one per id (src/user.ts): profile, posts, inbox, queue; its alarm
```

- **Posting.** Downread sends Markdown and a target URL. id-server renders the Markdown and publishes a JSON Feed with one item at `https://<name>.downread.net/posts/<random id>`. Then it delivers it right away, within the API call:
  - **To a feed that takes submissions** (a feedboard group, a post or comment there, any feed with RFC-4 `_submissions`), the post goes out as a **submission** ([RFC-4](https://github.com/bigwide-net/RFCs/blob/main/RFC-4-Feed-Submissions.md)) to `_submissions.url`. Comment feeds and archives without their own `_submissions` use those of the feed they belong to. The receiving server fetches the post, copies it, and sends the mentions itself.
  - **Otherwise**, it goes out as a **webmention** ([RFC-11](https://github.com/bigwide-net/RFCs/blob/main/RFC-11-Mentions.md)) to the endpoint in the target host's `/.well-known/host-meta.json`. Every other host the post names as `@host` (at most 20) gets a mention by name, from the queue, with retries for about a day.
  - **If the target takes neither**, the post is removed again, and the answer is `422 no_endpoint`.
- **Post feeds.** Each item carries:
  - `authors[0].name`, the display name;
  - `_source.inReplyTo`, the target (left out when the target is a domain root, `https://example.com/`, which is a mention by name);
  - `_source.markdown`, the Markdown as sent;
  - `_source.accounts.socialspec`, `@<name>.downread.net`. Feedboard needs this to accept comments on external feeds, and to notify the poster of replies.
- **After 6 hours** (`POST_TTL_HOURS`) the alarm takes the post offline, and its URL answers `410`. Feedboard copied it at submission. For 30 days the id keeps the post's id and target, never served, so replies that arrive later can still be verified.
- **Receiving.** Every id has `/.well-known/host-meta.json` with:
  - the link `https://bigwide.net/ns/mention` to `/pups/mention`, its webmention endpoint (RFC-11 "Discovery");
  - the properties `https://bigwide.net/ns/name` and `https://bigwide.net/ns/summary`.

  This is how feedboard and other servers find where to send notifications: RFC-11 has no field for it in a feed.
- **What gets into the inbox.** Webmentions are answered with `202` and checked by the alarm (pups-inbox). A post gets into the inbox if it names `@<name>.downread.net`, or replies to one of the id's posts. That includes the copies a feedboard group republished, which carry the id's account.
- **The inbox** is an RFC-12 JSON Feed ([pups-inbox](../lib/pups-inbox)):
  - at most 100 items, 10 per site, mentions kept for 30 days;
  - every item has a *Dismiss* action (RFC-9) whose URL carries the id's capability key, and a link to a confirmation page for readers without actions.
- **Ids talking to each other.** A Worker's requests to its own zone don't reach it. So id-server delivers requests to the hosts of ids to itself: one id mentioning another, and fetching its post to check it.

## API

`https://<domain>/api/v1/…`:
- authorization: `Authorization: Bearer <token>` (`API_TOKENS`);
- JSON in and out;
- errors are `{"error": "<code>", "message": "…"}`;
- `userId` is Downread's id of the user, a string (or integer) of at most 128 characters.

### `GET /names/<name>?userId=<userId>[&domain=<domain>]`

The quick check whether a name can be registered. Names are lowercased. `userId` is the user who asks; it is required while [name moderation](#name-moderation) is on.

```json
{ "name": "tim", "host": "tim.downread.net", "available": false, "reason": "taken", "message": "This name is taken" }
```

`reason` is one of:
- `invalid`: 3 to 30 characters (`NAME_MIN_LENGTH`, `NAME_MAX_LENGTH`), `a-z`, `0-9` and single hyphens inside;
- `reserved`: the built-in list in `src/names.ts`, plus `RESERVED_NAMES`;
- `taken`: by an id, or by a deleted or renamed id whose name isn't released yet;
- `refused`: the language model refused it, with `category` (`adult`, `offensive` or `misleading`) and its reason in `message`.

A name that needs the model can also answer:
- `429 too_many_checks`, with `Retry-After` (seconds until midnight UTC);
- `503 moderation_unavailable`: the model gave no answer, so try again.

### `POST /users`

```json
{ "userId": "u-123", "name": "tim", "displayName": "Tim", "description": "optional", "domain": "optional, default: the first in DOMAINS" }
```

- **`201`**: the user, as below.
- **`409`**: `user_exists` (one id per user) or `name_taken`.
- **`400`**: `invalid_name`, `reserved_name`, `invalid_domain` or `invalid_request`.
- **`422`**: `refused_name`, with `category`.
- **`429`** or **`503`**, as for the check.

Limits: `displayName` 1 to 100 characters, `description` up to 300.

### `GET /users/<userId>`

```json
{ "userId": "u-123", "name": "tim", "domain": "downread.net", "host": "tim.downread.net", "displayName": "Tim", "description": "", "createdAt": "2026-12-09T10:00:00Z" }
```

`404` if the user has no id. After a rename, the user also has `renamedAt` and `nextRenameAt`, when the next rename is possible.

### `POST /users/<userId>/rename`

`{"name": "new-name", "domain": "optional, default: the id's domain"}` gives the id a new name. Answers the user.

- **Interval.** At most once per `RENAME_INTERVAL_DAYS` (28). Registering doesn't count, so a new user can fix their name right away. Too soon: `429 rename_too_soon` with `nextRenameAt`.
- **Checks.** The new name is checked like a registration, model included. The same name gets `400 same_name`.
- **The inbox** moves to the new host, and its Dismiss URLs with it.
- **The old name** stays taken like that of a deleted id (`NAME_RELEASE_DAYS`), so nobody can pose as the user under it.
- **The old host** serves only the posts that are still online, until they expire; then it is gone. It has no `host-meta.json` and no webmention endpoint any more. So replies to posts made under the old name, and mentions of `@old-name`, no longer arrive.

### `PATCH /users/<userId>`

`{"displayName": "…", "description": "…"}`, either or both. Answers the user.

Posts that are already online keep the name they were published with. `host-meta.json` may be cached for 5 minutes, by others for up to a day.

### `DELETE /users/<userId>`

`204`. The id's data is deleted (inbox, posts, queue), and its host answers `404`.

The name stays taken for `NAME_RELEASE_DAYS` (default `0`: forever). The same user can register a new id. Copies that other sites made of the id's posts stay there.

### `POST /users/<userId>/posts`

```json
{ "markdown": "Agreed, **very much**.", "target": "https://board.example/groups/g/posts.json#p-12", "title": "optional" }
```

Markdown:
- may use styles, links, code, quotes, images, tables, lists and headlines ([RFC-5](https://github.com/bigwide-net/RFCs/blob/main/RFC-5-Comment-HTML.md)), and bare URLs become links;
- no raw HTML;
- links and images need absolute http(s) URLs;
- at most `MAX_POST_CHARS` (10,000) characters.

Whether the target accepts a title, and how long a post may be there, is up to the target. Feedboard forbids titles on comments on external feeds by default.

`201`:

```json
{
  "url": "https://tim.downread.net/posts/Xk3…",
  "source": "https://tim.downread.net/posts/Xk3…#Xk3…",
  "expiresAt": "2026-12-09T16:00:00Z",
  "delivery": { "protocol": "rfc4", "endpoint": "https://board.example/groups/g/comment", "status": 201, "statusUrl": "https://board.example/…/status/…" }
}
```

- `delivery.protocol` is `rfc4` (submission) or `rfc11` (webmention).
- `statusUrl` is RFC-4's status page. Downread can poll it to see whether the post was published or is waiting for a moderator.
- `delivery.message` is what the endpoint said, if anything.

Errors:

| Status | `error` | Meaning |
| --- | --- | --- |
| `400` | `invalid_target`, `invalid_request` | Not an absolute http(s) URL, or the id's own host. |
| `422` | `invalid_content` | The Markdown breaks a rule; `message` says which. |
| `422` | `no_endpoint` | The target takes neither submissions nor mentions. |
| `422` | `rejected` | The endpoint refused it (4xx). `message` and `delivery` hold what it said. |
| `422` / `502` | `target_unreachable` | The target can't be read (gone, or an error). |
| `502` | `delivery_failed` | The endpoint failed (5xx, 429, network error). Try again later. |
| `429` | `too_many_posts` | More than `POSTS_PER_HOUR` (30) posts in the last hour. |

On any error, the post is removed again.

### `GET /users/<userId>/inbox`

The inbox, an RFC-12 JSON Feed (`application/feed+json`), newest first. Items have:
- `_inbox.type`: `mention` (names the id) or `reply` (answers one of its posts);
- `_inbox.source`: the post;
- `_inbox.target`: the id's root, or the post answered;
- an excerpt in `content_html`;
- `authors[0].name`.

The feed-level `_actions.templates.dismiss` is the RFC-9 action. It is a capability URL on the id's host, which the frontend may also call directly (`POST`, CORS `*`). Don't show it to anyone but the user.

### `POST /users/<userId>/inbox/dismiss`

`{"id": "<item id>"}`. Answers `{}`, or `404` if the item isn't in the inbox.

## Public URLs of an id

| Path | |
| --- | --- |
| `/.well-known/host-meta.json` | The webmention endpoint, name and description. CORS. |
| `/posts/<id>` | A post's feed (`application/feed+json`) while it is online, then `410`. CORS. |
| `/pups/mention` | The webmention endpoint (RFC-11): `202`, then checked by the alarm. CORS. |
| `/pups/inbox/action?id=…&key=…` | The Dismiss action (RFC-9), with the id's capability key. CORS. |
| `/pups/inbox/dismiss?id=…&key=…` | The confirmation page for readers without actions. |

Everything else, including `/`, answers `404`. The apex of each domain serves only the API.

## Setup

1. `npm install` (with `lib/` next to this folder, as in the repository).
2. `npx wrangler d1 create id-directory`, put the database id into `wrangler.jsonc`, then `npm run migrate`. Run it again after updates that add migrations.
3. Secrets:
   - `npx wrangler secret put API_TOKENS`: one or more tokens, comma-separated (for rotation);
   - `npx wrangler secret put INBOX_SECRET`: a random text of at least 32 characters. Changing it invalidates the Dismiss URLs in all inboxes.
   - `npx wrangler secret put NAME_MODERATION_API_KEY`: an OpenRouter API key, for [name moderation](#name-moderation).
4. For each domain in `DOMAINS`:
   - add the domain to Cloudflare;
   - add proxied DNS records for the apex and `*` (e.g. `AAAA` to `100::`);
   - add both routes to `wrangler.jsonc` (`downread.net/*`, `*.downread.net/*`).

   Cloudflare's Universal SSL covers the apex and the first-level wildcard.
5. `npm run deploy`.

To add a domain later, add it to `DOMAINS` and the routes, and deploy. Ids on the domains listed earlier keep working as long as they stay in the list.

### Name moderation

New names are rated by a language model, through an OpenAI-compatible API (OpenRouter by default, model `openai/gpt-5-nano`; `src/moderation.ts`). It refuses three kinds of names:
- **adult**: sexual or pornographic;
- **offensive**: slurs, insults, hate, glorified violence, profanity;
- **misleading**: impersonating brands, organizations, public figures, or Downread and its staff, or claiming an official role.

This applies to the check, to registrations and to renames.

- **When the model is asked.** Only after the free checks (rules, reserved list, directory) pass, and only once per name: every verdict is kept in D1 (`name_verdicts`), whoever asked.
- **Daily limits.** New ratings count against `NAME_CHECKS_PER_DAY` (10) per user and UTC day, and `NAME_CHECKS_PER_DAY_TOTAL` (2000) for everybody. Over a limit, the answer is `429`. Names rated before cost nothing.
- **Off** without the secret `NAME_MODERATION_API_KEY`.
- **Correcting a verdict.** Update or delete its row, e.g.:

```
npx wrangler d1 execute id-directory --remote --command "UPDATE name_verdicts SET allowed = 1 WHERE name = 'dickens'"
```

A deleted row has the name rated again next time.

### Configuration

| Variable | Default | |
| --- | --- | --- |
| `DOMAINS` | `downread.net` | The domains of ids, comma-separated; the first is the default for new ids. |
| `POST_TTL_HOURS` | `6` | How long posts are online. |
| `NAME_RELEASE_DAYS` | `0` | How long the name of a deleted id stays taken; `0`: forever. |
| `NAME_MIN_LENGTH`, `NAME_MAX_LENGTH` | `3`, `30` | |
| `RESERVED_NAMES` | | More reserved names, comma-separated. |
| `MAX_POST_CHARS` | `10000` | |
| `POSTS_PER_HOUR` | `30` | Per id; `0`: unlimited. |
| `RENAME_INTERVAL_DAYS` | `28` | How often a user may rename their id. |
| `NAME_CHECKS_PER_DAY` | `10` | Names the model rates per user and UTC day. |
| `NAME_CHECKS_PER_DAY_TOTAL` | `2000` | The same for all users together; `0`: unlimited. |
| `NAME_MODERATION_MODEL`, `NAME_MODERATION_ENDPOINT` | `openai/gpt-5-nano`, `https://openrouter.ai/api/v1` | The model and the OpenAI-compatible API. |
| `NAME_MODERATION_API_KEY` | | **Secret.** Without it, names aren't rated. |
| `API_TOKENS` | | **Secret.** The tokens of the Downread backend. Without, the API answers `503`. |
| `INBOX_SECRET` | | **Secret.** The capability keys of the inbox actions derive from it. |

## Limits and notes

- **One site's view of many ids.** Every id posts from Cloudflare's addresses. Feedboard allows 60 requests per minute per IP, but counts its moderation queue per source host, so per id.
- **Re-checks after 6 hours.** A server that checks a webmention again after the post went offline gets a `410`, and removes the mention (RFC-11). Feedboard doesn't, except when the same source is sent again.
- **Editing and deleting posts** isn't supported yet. It would mean sending the webmention again, with `410` for a delete.
- **Polling.** Downread has to poll the inbox; there is no callback yet.
- **SSRF.** `global_fetch_strictly_public` keeps fetches away from private addresses.

## Development

```
npm install
npm test           # vitest with @cloudflare/vitest-plugin: D1, Durable Objects and alarms in workerd, a fake network
npm run typecheck
```

| File | |
| --- | --- |
| `src/routes.ts` | Routing by host; CORS for the public paths. |
| `src/api.ts` | The REST API. |
| `src/directory.ts` | The D1 directory. |
| `src/names.ts` | Name rules, the reserved list, recognizing the host of an id, and `checkName` (all checks, model and limits included). |
| `src/moderation.ts` | Rating names with the language model. |
| `src/user.ts` | The `IdUser` Durable Object: storage, the pups-inbox receiver, public requests, the alarm, retiring a renamed id. |
| `src/post.ts` | Post feeds and their delivery (RFC-4, RFC-11). |
| `src/config.ts` | Variables and their defaults. |
