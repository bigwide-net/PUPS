# id-server

Minimal ids for Downread users: `<name>.downread.net`. A Downread user can comment and post on other sites with it, such as feedboard groups (rssmention), receives notifications in an inbox, and can act as the id on other sites, e.g. vote in a poll or read a personal feed, with identity tokens. An id has a display name and a short description, nothing more: no profile, no public feed, no pages.

Only the Downread backend talks to id-server, through an internal REST API with a secret token. The public side is the part other sites see:
- each post, a stand-alone JSON Feed online for 6 hours;
- `host-meta.json`, which names the webmention endpoint and the keys of the id's identity tokens;
- the webmention endpoint itself;
- the inbox actions;
- the key set that checks identity tokens.

> **Experimental**, like the rest of this repository. The API may change.

## How it works

```
downread.net/api/v1/*  ── internal REST API (Bearer token) ── Downread backend
*.downread.net/*       ── public: host-meta.json, /posts/<id>, /pups/mention, /pups/inbox/*, /pups/jwks.json
        │
   Worker (src/index.ts, src/routes.ts)
        ├── D1 "id-directory": names ↔ Downread userIds (src/directory.ts; only the API reads it)
        └── Durable Object IdUser, one per id (src/user.ts): profile, posts, inbox, mention senders, queue, signing key; its alarm
```

- **Posting.** Downread sends Markdown and a target URL. id-server renders the Markdown and publishes a JSON Feed with one item at `https://<name>.downread.net/posts/<random id>`. Then it delivers it right away, within the API call:
  - **To a feed that takes submissions** (a feedboard group, a post or comment there, any feed with Feed Submissions `_submissions`), the post goes out as a **submission** ([Feed Submissions](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md)) to `_submissions.url`. Comment feeds and archives without their own `_submissions` use those of the feed they belong to. The receiving server fetches the post, copies it, and sends the mentions itself.
  - **Otherwise**, it goes out as a **webmention** ([Mentions](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Mentions.md)) to the endpoint in the target host's `/.well-known/host-meta.json`. Every other host the post names as `@host` (at most 20) gets a mention by name, from the queue, with retries for about a day.
  - **If the target takes neither**, the post is removed again, and the answer is `422 no_endpoint`.
- **Post feeds.** Each item carries:
  - `authors[0].name`, the display name;
  - `_source.inReplyTo`, the target (left out when the target is a domain root, `https://example.com/`, which is a mention by name);
  - `_source.markdown`, the Markdown as sent;
  - `_source.accounts.socialspec`, `@<name>.downread.net`. Feedboard needs this to accept comments on external feeds, and to notify the poster of replies.
- **After 6 hours** (`POST_TTL_HOURS`) the alarm takes the post offline, and its URL answers `410`. Feedboard copied it at submission. For 30 days the id keeps the post's id and target, never served, so replies that arrive later can still be verified.
- **Receiving.** Every id has `/.well-known/host-meta.json` with:
  - the link `https://bigwide.net/ns/mention` to `/pups/mention`, its webmention endpoint (Mentions "Discovery");
  - the properties `https://bigwide.net/ns/name` and `https://bigwide.net/ns/summary`.

  This is how feedboard and other servers find where to send notifications: the Mentions RFC has no field for it in a feed.
- **What gets into the inbox.** Webmentions are answered with `202` and checked by the alarm (pups-inbox). A post gets into the inbox if it names `@<name>.downread.net`, or replies to one of the id's posts. That includes the copies a feedboard group republished, which carry the id's account.
- **Forwarded mentions** ([Mentions "Forwarded mentions"](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Mentions.md)). A domain, such as an organization's, may forward the mentions it receives to the id, with `via=https://<its host>/`. The id takes them only from the hosts in its list of senders ([`/mention-senders`](#get-usersuseridmention-senders)), empty at first; others get `403 sender_not_allowed` at once. They are checked as the forwarding domain would check them, and arrive with `_inbox.via`. The list moves along when the id is renamed.
- **The inbox** is a PUPS Inbox JSON Feed ([pups-inbox](../lib/pups-inbox)):
  - at most 100 items, 10 per site, mentions kept for 30 days;
  - every item has a *Dismiss* action (Feed Actions) whose URL carries the id's capability key, and a link to a confirmation page for readers without actions.
- **[Identity tokens](https://github.com/bigwide-net/RFCs/blob/main/Identity-and-Access/Identity-Tokens.md)**. Downread asks for a token for one other site. The token is a JWT, signed with the id's own key, that says "`<name>.downread.net` acts here, through Downread". Downread sends it as `Authorization: Bearer` with the request to that site.
  - **How the site checks it.** It fetches the id's `host-meta.json` and takes the link `https://bigwide.net/ns/identity-keys`: its `href` is the key set, `/pups/jwks.json`, and its property `https://bigwide.net/ns/issuer` the issuer, `https://<name>.downread.net`. Nothing else is needed.
  - **An id is no PUPS server.** It has no `personal-storage` link, no OAuth, no consent screen and no uploads. Apps can't sign in with an id. Only the Downread backend gets tokens, through the API, so Downread has to make sure that the user knows when it acts as them (Identity Tokens "Using identity tokens in an app").
  - **The key** is an RSA key of 2048 bits, one per id, made with the id's first token and kept in its Durable Object. Before that, the key set is empty.
- **Ids talking to each other.** A Worker's requests to its own zone don't reach it. So id-server delivers requests to the hosts of ids to itself: one id mentioning another, and fetching its post to check it.

## API

`https://<domain>/api/v1/…`:
- authorization: `Authorization: Bearer <token>` (`API_TOKENS`);
- JSON in and out;
- errors are `{"error": "<code>", "message": "…"}`;
- `userId` is Downread's id of the user, a string (or integer) of 1 to 128 letters, digits and `_ . : $ -`.

### `GET /names/<name>?userId=<userId>[&domain=<domain>]`

The quick check whether a name can be registered. Names are lowercased. `userId` is the user who asks; it is required while [moderation](#moderation) is on.

```json
{ "name": "tim", "host": "tim.downread.net", "available": false, "reason": "taken", "message": "This name is taken" }
```

`reason` is one of:
- `invalid`: 3 to 30 characters (`NAME_MIN_LENGTH`, `NAME_MAX_LENGTH`), `a-z`, `0-9` and single hyphens inside;
- `reserved`: the built-in lists in `src/names.ts` (names, words that pose as staff or the service as any part between hyphens, such as `admin-tim` or `tim-support`, and prefixes such as `admin…`), plus `RESERVED_NAMES`;
- `taken`: by an id, or by a deleted or renamed id whose name isn't released yet;
- `refused`: the language model refused it, with `category` (`adult`, `offensive` or `misleading`) and its reason in `message`.

A name that needs the model can also answer:
- `429 too_many_checks`, with `Retry-After` in seconds: the user had `CHECKS_PER_USER` ratings in the last 24 hours (then every check is refused, see [Moderation](#moderation)), or all users together had `NAME_CHECKS_PER_DAY_TOTAL` today;
- `503 moderation_unavailable`: the model gave no answer, so try again.

### `POST /users`

```json
{ "userId": "u-123", "name": "tim", "displayName": "Tim", "description": "optional", "domain": "optional, default: the first in DOMAINS" }
```

- **`201`**: the user, as below.
- **`409`**: `user_exists` (one id per user) or `name_taken`.
- **`400`**: `invalid_name`, `reserved_name`, `invalid_domain` or `invalid_request`.
- **`422`**: `refused_name` with `category`, or `refused_content` with `field` (`displayName` or `description`) and `category`. The name, the display name and the description are [rated together](#moderation); only one text is named, the worst. A description must not contain links or web addresses (refused without the model).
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
- **Checks.** The new name is checked like a registration, together with the display name and description, model included. The same name gets `400 same_name`.
- **The inbox** moves to the new host, and its Dismiss URLs with it.
- **The old name** stays taken like that of a deleted id (`NAME_RELEASE_DAYS`), so nobody can pose as the user under it.
- **The redirect.** The old host's `host-meta.json` has only the property `https://bigwide.net/ns/redirect-profile`, the new host's links the old one as `https://bigwide.net/ns/former-profile` ([Site Profiles, Moving to another domain](https://github.com/bigwide-net/RFCs/blob/main/Identity-and-Access/Site-Profiles.md#moving-to-another-domain)). Readers that support moves then follow the new name. After several renames, every old name leads straight to the current one. A redirect ends when its name is given to another user, or the id is deleted. Names given up before the server had redirects have none.
- **The old host** otherwise serves only the posts that are still online, until they expire. It has no webmention endpoint any more. So replies to posts made under the old name, and mentions of `@old-name`, no longer arrive.
- **Identity tokens** of the old name stop working at once, read tokens included: no site finds their key any more. The new name starts with a new key and an empty log. Sites that knew the user by the old name, e.g. as a moderator, don't know the new one.

### `PATCH /users/<userId>`

`{"displayName": "…", "description": "…"}`, either or both. Answers the user.

Changed texts are [rated](#moderation) with the name, and refused like a registration (`422 refused_content`, `429`, `503`).

Posts that are already online keep the name they were published with. `host-meta.json` may be cached for 5 minutes, by others for up to a day.

### `DELETE /users/<userId>`

`204`. The id's data is deleted (inbox, posts, queue, signing key), and its host answers `404`, as do the hosts of its old names.

The name stays taken for `NAME_RELEASE_DAYS` (default `0`: forever). The same user can register a new id. Copies that other sites made of the id's posts stay there.

### `POST /users/<userId>/posts`

```json
{ "markdown": "Agreed, **very much**.", "target": "https://board.example/groups/g/posts.json#p-12", "title": "optional" }
```

Markdown:
- may use styles, links, code, quotes, images, tables, lists and headlines ([Comment HTML](https://github.com/bigwide-net/RFCs/blob/main/HTML/Comment-HTML.md)), and bare URLs become links;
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
  "delivery": { "protocol": "submission", "endpoint": "https://board.example/groups/g/comment", "status": 201, "statusUrl": "https://board.example/…/status/…" }
}
```

- `delivery.protocol` is `submission` (Feed Submissions) or `mention` (Mentions). Both are webmentions.
- `statusUrl` is Feed Submissions' status page. Downread can poll it to see whether the post was published or is waiting for a moderator.
- `delivery.message` is what the endpoint said, if anything.

Errors:

| Status | `error` | Meaning |
| --- | --- | --- |
| `400` | `invalid_target`, `invalid_request` | Not an absolute http(s) URL, or the id's own host. |
| `422` | `invalid_content` | The Markdown breaks a rule; `message` says which. |
| `422` | `no_endpoint` | The target takes neither submissions nor mentions. |
| `422` | `rejected` | The endpoint refused it (4xx). `message` and `delivery` hold what it said. |
| `422` | `target_restricted` | The target is in a [restricted feed](https://github.com/bigwide-net/RFCs/blob/main/Identity-and-Access/Restricted-Feeds.md). Posts of ids are public and not encrypted, so they never answer one. |
| `422` / `502` | `target_unreachable` | The target can't be read (gone, or an error). |
| `502` | `delivery_failed` | The endpoint failed (5xx, 429, network error). Try again later. |
| `429` | `too_many_posts` | More than `POSTS_PER_HOUR` (30) posts in the last hour. |

On any error, the post is removed again.

### `POST /users/<userId>/identity-tokens`

```json
{ "audience": "https://polls.example.com", "read": false }
```

An identity token for the site `audience`: one `https` origin, without a path, not even `/`, and no IP address or local name.

- **Without `read`**, a token for one action, valid for 60 seconds. Get a new one for every request: sites may refuse a token they have seen before.
- **With `"read": true`**, a read token, valid for 24 hours and good only for fetching feeds at that site. Keep it, and use it for every fetch there until shortly before `expiresAt`.

`200`:

```json
{ "token": "eyJ0eXAiOiJhdCtqd3Qi…", "audience": "https://polls.example.com", "read": false, "expiresAt": "2026-12-11T10:01:00Z" }
```

Send the token only to `audience`, and only with a request that the user knowingly makes as their id: a click on a control that says so, or the fetch of a feed that they subscribed to as themselves.

Errors:

| Status | `error` | Meaning |
| --- | --- | --- |
| `400` | `invalid_audience` | Not one `https` origin. |
| `400` | `invalid_request` | `audience` is missing, or `read` is no boolean. |
| `429` | `too_many_tokens` | More than `IDENTITY_TOKENS_PER_MINUTE` (60) tokens in the last minute; `Retry-After: 60`. |

### `GET /users/<userId>/identity-tokens`

Where the id acted in the last 30 days, the latest first. Show it to the user:

```json
{ "uses": [{ "audience": "https://polls.example.com", "count": 3, "reads": 1, "last": "2026-12-11T10:00:00Z" }] }
```

`count` is the number of tokens for the site, and `reads` how many of them were read tokens.

### `GET /users/<userId>/inbox`

The inbox, a PUPS Inbox JSON Feed (`application/feed+json`), newest first. Items have:
- `_inbox.type`: `mention` (names the id) or `reply` (answers one of its posts);
- `_inbox.source`: the post;
- `_inbox.target`: the id's root, or the post answered;
- `_inbox.via`: for a forwarded mention, the domain that forwarded it, `https://<host>/`; `_inbox.target` is then that domain's root;
- an excerpt in `content_html`;
- `authors[0].name`.

The feed-level `_actions.templates.dismiss` is the feed action. It is a capability URL on the id's host, which the frontend may also call directly (`POST`, CORS `*`). Don't show it to anyone but the user.

### `POST /users/<userId>/inbox/dismiss`

`{"id": "<item id>"}`. Answers `{}`, or `404` if the item isn't in the inbox.

### `GET /users/<userId>/mention-senders`

The hosts whose forwarded mentions the id accepts, a JSON array: `["example.org"]`. `[]` at first.

### `PUT /users/<userId>/mention-senders`

Replaces the list: a JSON array of at most 100 distinct host names, lowercase, without scheme or port, with at least one dot, e.g. `["example.org", "news.example.com"]`. Answers the stored list, or `400 invalid_request`.

## Public URLs of an id

| Path | |
| --- | --- |
| `/.well-known/host-meta.json` | The webmention endpoint, the link to the key set with its issuer, name and description, and the id's old names. On an old name, only the redirect. CORS. |
| `/posts/<id>` | A post's feed (`application/feed+json`) while it is online, then `410`. CORS. |
| `/pups/mention` | The webmention endpoint (Mentions): `202`, then checked by the alarm; `403 sender_not_allowed` for a forwarded mention from a host not in the id's list. CORS. |
| `/pups/inbox/action?id=…&key=…` | The Dismiss action (Feed Actions), with the id's capability key. CORS. |
| `/pups/inbox/dismiss?id=…&key=…` | The confirmation page for readers without actions. |
| `/pups/jwks.json` | The public key that checks the id's identity tokens, a JWK Set; empty before the first token. CORS, cacheable for 10 minutes. |

Everything else, including `/`, answers `404`. The apex of each domain serves only the API.

## Setup

1. `npm install` (with `lib/` next to this folder, as in the repository).
2. `npx wrangler d1 create id-directory`, put the database id into `wrangler.jsonc`, then `npm run migrate`. Run it again after updates that add migrations. To keep the data in one region, see [Data location](#data-location) first.
3. Secrets:
   - `npx wrangler secret put API_TOKENS`: one or more tokens, comma-separated (for rotation);
   - `npx wrangler secret put INBOX_SECRET`: a random text of at least 32 characters. Changing it invalidates the Dismiss URLs in all inboxes.
   - `npx wrangler secret put NAME_MODERATION_API_KEY`: an OpenRouter API key, for [moderation](#moderation).
4. For each domain in `DOMAINS`:
   - add the domain to Cloudflare;
   - add proxied DNS records for the apex and `*` (e.g. `AAAA` to `100::`);
   - add both routes to `wrangler.jsonc` (`downread.net/*`, `*.downread.net/*`).

   Cloudflare's Universal SSL covers the apex and the first-level wildcard.
5. `npm run deploy`.

To add a domain later, add it to `DOMAINS` and the routes, and deploy. Ids on the domains listed earlier keep working as long as they stay in the list.

### Data location

By default, Cloudflare puts the directory and the ids' Durable Objects where it sees fit. To keep them in one jurisdiction, such as the EU:

- create the database there: `npx wrangler d1 create id-directory --jurisdiction eu`. This can't be changed later;
- set `JURISDICTION` to `eu`. The Durable Objects of the ids then run and store their data only there.

Set both before the first id is registered: with another `JURISDICTION`, a name is another, empty Durable Object.

What stays outside:
- the Worker itself runs wherever a request arrives, and reaches the database and the objects from there;
- Cloudflare logs the ids of Durable Objects outside the jurisdiction, for billing and debugging;
- Workers Logs (`observability` in `wrangler.jsonc`) may be stored anywhere, with the hosts of ids and the URLs of requests in them. Turn it off (`"enabled": false`) if that matters;
- [moderation](#moderation) sends new names, display names and descriptions to the language model's API.

`wrangler dev` and the tests can't run with `JURISDICTION`: workerd has no jurisdictions.

### Moderation

Everything an id publishes is rated by a language model, through an OpenAI-compatible API (OpenRouter by default, model `openai/gpt-5.4-nano`; `src/moderation.ts`): its name, its display name and its description. It refuses three kinds of texts:
- **adult**: sexual or pornographic;
- **offensive**: slurs, insults, hate, glorified violence, profanity;
- **misleading**: impersonating brands, organizations, public figures, or Downread and its staff, or claiming an official role.

- **One call per profile.** Registrations, renames and changes send all three texts in one call; the answer names the text it refuses (`field`). The quick check (`GET /names/…`) rates the name alone.
- **Free checks first.** The rules, the reserved lists, the directory, and links in the description (refused, never sent).
- **Each text rated once.** Verdicts are kept in D1: names in `name_verdicts`, profiles in `profile_verdicts` by a SHA-256 hash of the three texts (the texts themselves aren't kept there). An unchanged profile, and a name rated before, cost nothing. A name refused once is refused at once, also inside a profile.
- **Per user: `CHECKS_PER_USER` (5) ratings in any 24 hours.** Only calls to the model count. After them, the user gets **nothing** checked, so nothing registered, renamed or changed, not even what would be free, until the oldest of them is 24 hours old (`429 too_many_checks` with `Retry-After`). Log: `check_log`, pruned after a day.
- **For everybody: `NAME_CHECKS_PER_DAY_TOTAL` (2000)** ratings per UTC day.
- **Off** without the secret `NAME_MODERATION_API_KEY`: no ratings, no limits; the rules and the link rule still apply.
- **Correcting a verdict.** Update or delete its row, e.g.:

```
npx wrangler d1 execute id-directory --remote --command "UPDATE name_verdicts SET allowed = 1 WHERE name = 'dickens'"
```

A deleted row has the name rated again next time. A refused profile has only its hash: delete all `profile_verdicts` rows with `allowed = 0` of that time (`checked_at`) to have them rated again.

### Configuration

| Variable | Default | |
| --- | --- | --- |
| `DOMAINS` | `downread.net` | The domains of ids, comma-separated; the first is the default for new ids. |
| `JURISDICTION` | | Where the ids' Durable Objects run and store their data, e.g. `eu` ([Data location](#data-location)). Empty: anywhere. |
| `POST_TTL_HOURS` | `6` | How long posts are online. |
| `NAME_RELEASE_DAYS` | `0` | How long the name of a deleted id stays taken; `0`: forever. |
| `NAME_MIN_LENGTH`, `NAME_MAX_LENGTH` | `3`, `30` | |
| `RESERVED_NAMES` | | More reserved names, comma-separated; `*` matches anything (`team-*`). |
| `MAX_POST_CHARS` | `10000` | at most 20000 |
| `POSTS_PER_HOUR` | `30` | Per id; `0`: unlimited. |
| `RENAME_INTERVAL_DAYS` | `28` | How often a user may rename their id. |
| `IDENTITY_CLIENT_ID` | `https://<first domain>/` | The `client_id` in identity tokens: the app that acts for the users. |
| `IDENTITY_TOKENS_PER_MINUTE` | `60` | Per id; `0`: unlimited. |
| `CHECKS_PER_USER` | `5` | Ratings by the model per user in any 24 hours; after them, nothing is checked for the user until the oldest is a day old. |
| `NAME_CHECKS_PER_DAY_TOTAL` | `2000` | The same for all users together; `0`: unlimited. |
| `NAME_MODERATION_MODEL`, `NAME_MODERATION_ENDPOINT` | `openai/gpt-5.4-nano`, `https://openrouter.ai/api/v1` | The model and the OpenAI-compatible API. |
| `NAME_MODERATION_API_KEY` | | **Secret.** Without it, names aren't rated. |
| `API_TOKENS` | | **Secret.** The tokens of the Downread backend. Without, the API answers `503`. |
| `INBOX_SECRET` | | **Secret.** The capability keys of the inbox actions derive from it. |

## Limits and notes

- **One site's view of many ids.** Every id posts from Cloudflare's addresses. Feedboard allows 60 requests per minute per IP, but counts its moderation queue per source host, so per id.
- **Re-checks after 6 hours.** A server that checks a webmention again after the post went offline gets a `410`, and removes the mention. Feedboard doesn't, except when the same source is sent again.
- **Editing and deleting posts** isn't supported yet. It would mean sending the webmention again, with `410` for a delete.
- **Polling.** Downread has to poll the inbox; there is no callback yet.
- **No key rotation.** An id's signing key can't be replaced yet. Deleting the id, or renaming it, ends its key.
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
| `src/names.ts` | Name rules, the reserved lists, the link rule, recognizing the host of an id, `checkName` and `checkProfile` (all checks, model and limits included). |
| `src/moderation.ts` | Rating names and profiles with the language model. |
| `src/user.ts` | The `IdUser` Durable Object: storage, the pups-inbox receiver, identity tokens (key, key set, log), public requests, the alarm, retiring a renamed id. |
| `src/post.ts` | Post feeds and their delivery (Feed Submissions, Mentions). |
| `src/config.ts` | Variables and their defaults; the Durable Object namespace of the ids. |
