# PUPS for PHP

A **[Personal Upload Server](https://github.com/bigwide-net/RFCs/blob/main/PUPS/PUPS.md)** (PUPS, `spec_version` 0.1) for ordinary shared web hosting. It lets apps upload files to your own domain: an app only needs your domain name, asks for permission with OAuth 2.1 + PKCE, and gets a token that can write the paths you approved. Everything uploaded is public, except in the [private areas](#private-areas).

> **Experimental:** PUPS is at an experimental stage. Expect backward-incompatible changes to the protocol, the configuration and the stored data between versions.

It needs **PHP 8.1 or later with the openssl extension** and a web server that reads `.htaccess` files (Apache or LiteSpeed, which is what cheap hosting plans run). There is no database, no Composer and no build step: you upload a folder. All data is in JSON files and plain files.

It implements the same protocol as the [Cloudflare Worker](../pups-cloudflare) and the [Bunny Edge Script](../pups-bunny):

- discovery (`host-meta.json`, the configuration document, RFC 8414 metadata);
- OAuth 2.1 with PKCE and Client ID Metadata Documents;
- the upload API with ETags, quota and rate limit, and the POST fallback for hosts that block `PUT` and `DELETE`;
- `host-meta.json` editing;
- [identity tokens](https://github.com/bigwide-net/RFCs/blob/main/Identity-and-Access/Identity-Tokens.md), with which apps act as you on other sites;
- owner pages:
  - setup with a one-time secret;
  - passkeys and password;
  - apps, with the links and properties of `host-meta.json`;
  - a server page with environment checks and the log;
- a homepage for your domain: [webpup](../webpup), installed from the owner pages with a theme of your choice.

## Install on shared hosting

These steps work on any host with PHP and `.htaccess`, such as Namecheap, Hostinger, IONOS, Strato, all-inkl or DreamHost. The names of the menu items differ from host to host.

1. **Pick the domain.** PUPS works best on a domain or subdomain of its own, e.g. `me.example.com`. Your apps will know you by it. In cPanel this is *Domains* or *Subdomains*; in hPanel, *Domains → Subdomains*. Give it its own folder (document root), e.g. `me.example.com/`.
   - You can also install PUPS in a folder of an existing website, e.g. `example.com/pups/`. See [Installing in a folder](#installing-in-a-folder).
   - Don't install PUPS on a domain that also runs other web applications, such as WordPress, a wiki or a forum. They share the origin of the owner pages, so a security hole in any of them puts your login at risk. With that login someone could sign in as you wherever you use your domain. Static files are fine.
2. **Turn on HTTPS** for that domain. Most hosts issue a free certificate automatically, e.g. through *SSL/TLS Status*, *AutoSSL* or *Let's Encrypt*.
3. **Choose PHP 8.1 or later** for it, e.g. in *Select PHP Version*, *MultiPHP Manager* or *PHP Configuration*.
4. **Download [pups-php.zip](https://github.com/bigwide-net/PUPS/releases/latest/download/pups-php.zip)**, upload it into the domain's folder with the hosting file manager, and unpack it there. If your host can't unpack zips, unpack it on your computer and upload the contents, e.g. by FTP. The zip holds everything the server needs and nothing else: `.htaccess`, `index.php`, `controller.php`, `config.example.php`, the license files and the folders `assets/`, `handler/`, `lib/` and `webpup/`. Include `.htaccess`: some FTP clients hide files that start with a dot. In this repository, these files are the folder `pups/` (and the `LICENSE`), and `scripts/make-zip.sh` packs them into the zip.
5. **Create `config.php`.** Copy `config.example.php` to `config.php` and set two values:
   - `origin`: your domain as `https://me.example.com`;
   - `setup_secret`: a long random value. Generate one with `openssl rand -base64 32` or a password manager.
6. **Open `https://me.example.com/pups/setup`.**
   - The page runs its checks: PHP version, HTTPS, the data folder, whether the `Authorization` header and the `PUT` and `DELETE` methods reach PHP, and whether discovery works. Fix what it reports as a problem.
   - Then enter the setup secret, and register a passkey or choose a password, or both. Setup works once; after that the page is gone.
   - `https://me.example.com/pups/setup#<setup secret>` fills in the secret for you. Treat that link like the secret itself.
   - Unless PUPS runs in a folder of a website, you can also start in an app that supports PUPS: enter your domain there, and signing in leads you through the setup first.
7. **The welcome page** checks in your browser that apps can find the server (`https://me.example.com/.well-known/host-meta.json` must link to `https://me.example.com/personal-storage.json`), shows any problem the server's checks found, and asks whether your domain should get a homepage (webpup). One click installs it; you can change or remove it later.

That's it. In an app that supports PUPS, enter `me.example.com`.

Your owner pages start at `https://me.example.com/pups/`. While your domain has no homepage, `https://me.example.com/` forwards there. To give it one, install webpup on the page *Homepage* (`/pups/homepage`), see [Homepage](#homepage).

**Optional:** move the data folder out of the web root. PUPS keeps everything in `data/` next to `index.php`, protected by `.htaccess`. If your host lets you create folders outside the web root (usually next to `public_html`), that is safer: set `'data_dir' => __DIR__ . '/../pups-data'` in `config.php`. PUPS creates the folder. The checks on the setup page tell you whether your host allows it, and give you the exact line.

**Updating:** unpack the new [pups-php.zip](https://github.com/bigwide-net/PUPS/releases/latest/download/pups-php.zip) over the old files. Your `config.php` and `data/` aren't part of the download, so they stay. So does an installed webpup, with its theme and settings: if the new PUPS comes with another version of it, the next request installs that one (PUPS notes the version it installed in `webpup-source.txt` in its data directory).

### When something doesn't work

| Symptom | Cause and fix |
| --- | --- |
| The host's 404 page for `/pups/setup` | `.htaccess` is not used: it wasn't uploaded, or the host doesn't allow it (`AllowOverride`), or `mod_rewrite` is off. With nginx, see [nginx](#nginx). |
| "PUPS is not configured correctly" | `config.php` is missing or has an error; the message says which. |
| "PUPS needs PHP 8.1 or later" | Choose a newer PHP version for the domain. |
| Check "Authorization header" fails | The web server drops the header before PHP sees it. The `.htaccess` rule that passes it on needs `mod_rewrite`. Ask the host to enable `CGIPassAuth On` for your folder. |
| Check "PUT and DELETE" warns | A firewall at the host blocks them. Nothing to do: PUPS tells apps to send writes through POST instead (`post_endpoint`). Uploads are then limited by PHP's `post_max_size`; the check says how large. |
| Check "Self-test" warns | The server can't connect to its own domain, so some checks were skipped. Everything else may still work. |
| Check "Discovery" fails, in a folder installation | `/.well-known/` requests don't reach PUPS; see [Installing in a folder](#installing-in-a-folder). |

### Installing in a folder

PUPS can live in a folder of an existing website, e.g. `https://example.com/pups/`. Create the folder `pups/` in the website's document root and unpack `pups-php.zip` in it:

- the endpoints are under `/pups/`;
- `storage_base` is `https://example.com/pups/`, so an app's files are at `https://example.com/pups/appdata/<app>/…`;
- the owner pages are at `/pups/pups/`, e.g. `/pups/pups/apps`, and `/pups/` forwards there;
- webpup can't be your homepage: it needs PUPS at the domain root.

Two things must still be at the domain root: `/.well-known/host-meta.json`, and the well-known files such as `/.well-known/about.md`. At the end of setup, PUPS writes a file `.well-known/.htaccess` into the domain's document root that sends these requests to PUPS. Static files that exist there take precedence. So do the folders that hosting providers use to prove domain control for HTTPS certificates (`acme-challenge`, `pki-validation`). If PHP can't write that file, the setup and server pages show its content, for you to upload yourself. The base path is detected from the URL of `index.php`; set `base_path` in `config.php` if that goes wrong.

### nginx

nginx ignores `.htaccess`. Send every request to `index.php`, except the domain validation folders:

```nginx
location ^~ /.well-known/acme-challenge/ { try_files $uri =404; }
location / {
    include fastcgi_params;
    fastcgi_param SCRIPT_FILENAME $document_root/index.php;
    fastcgi_param SCRIPT_NAME /index.php;
    fastcgi_pass unix:/run/php/php-fpm.sock;   # your PHP-FPM socket
}
```

nginx passes the `Authorization` header to PHP-FPM, and `PUT` and `DELETE` too. PHP serves webpup's files then, too. Don't let nginx serve uploads from `data_dir` itself: fresh reads (`GET` with `Authorization`) must reach PHP. Keep `data_dir` outside the web root, since `data/.htaccess` doesn't protect anything here (requests never reach the files directly with this configuration, but a mistake in it would expose them).

## Local setup (macOS)

For testing apps and clients on your own computer. PUPS clients only need the user's domain, and they discover it the same way every time: `https://<domain>/.well-known/host-meta.json`. That means **HTTPS on port 443** with a certificate the client trusts. PHP's built-in server speaks plain HTTP only, so [Caddy](https://caddyserver.com) handles TLS in front of it.

```sh
brew install php mkcert caddy
cd pups-php
scripts/setup-local.sh                                    # certificate, pups/config.php, Caddyfile.local
echo '127.0.0.1 alice-php.pups.test' | sudo tee -a /etc/hosts
scripts/serve-local.sh
```

Then open <https://alice-php.pups.test/pups/setup> and enter the setup secret that `setup-local.sh` printed (it's also in `pups/config.php`).

`scripts/setup-local.sh [host name]` does four things:

1. Runs `mkcert -install`. This installs a local certificate authority that your browsers and system trust. It may ask for your password. For Firefox, also `brew install nss`.
2. Creates a certificate for the host name in `certs/`.
3. Creates `pups/config.php` with the origin, a random setup secret and two development settings:
   - `allow_private_clients`: test apps on your computer may be clients, e.g. `https://app.pups.test`, which also resolves to 127.0.0.1;
   - `extra_ca`: mkcert's CA, so that PUPS trusts those apps' certificates.
4. Writes `Caddyfile.local`.

`scripts/serve-local.sh` runs PHP's built-in server on `127.0.0.1:8080`, with 4 workers so that the setup checks can call the server while it answers, and Caddy on port 443. macOS lets normal users open port 443 on all interfaces; Linux needs `sudo sysctl net.ipv4.ip_unprivileged_port_start=443`, `sudo setcap cap_net_bind_service=+ep $(readlink -f $(which caddy))`, or another port with a port forward from 443. The log goes to the terminal and to `pups/data/pups.log`.

The default host name is `alice-php.pups.test`, so that it doesn't collide with other local test servers on `alice.pups.test`. Only one program can listen on port 443, so stop the other server first, or give one of them a second loopback address (`127.0.0.2 alice-php.pups.test` in `/etc/hosts`, plus `sudo ifconfig lo0 alias 127.0.0.2` and `bind 127.0.0.2` in the site block of `Caddyfile.local`).

**Plain HTTP:** for quick `curl` tests without TLS, create a `pups/config.php` with `'origin' => 'http://localhost:8080', 'allow_http' => true` and run `PHP_CLI_SERVER_WORKERS=4 php -S 127.0.0.1:8080 -t pups pups/index.php`. PUPS clients won't accept it.

## Using it

| URL | What |
| --- | --- |
| `/` | Your homepage: webpup, or an `index.html` of your own in the domain's folder. Without one, it forwards to `/pups/`. |
| `/pups/` | Start page of the owner pages. |
| `/pups/homepage` | **Homepage.** Install webpup, choose its theme, whether visitors see the theme browser and the “Running on PUPS” badge, or remove it. |
| `/pups/setup` | First-run setup with the setup secret (`#<secret>` fills it in): checks, then a passkey and/or a password. Gone after setup. `/oauth/authorize` starts it too, and then goes on with the app's request. |
| `/pups/apps` | **Your apps.** Every grant: the app's domain, its self-declared name, the permissions, when it was approved and last used. **Remove** ends an app's access at once; **Remove and delete its files** also deletes its `/appdata/<app>/` folder. For apps with `identity-tokens`, the sites where they acted as you in the last 30 days. Also lists the links and properties in `host-meta.json`, each removable. With mentions on, it shows how many are in your inbox. The key that signs identity tokens, with a button that replaces it. |
| `/pups/feed-settings` | **Feeds.** The kept feeds with who can read them (the members of restricted feeds) and their WebSub subscribers, and real-time updates (WebSub): on or off, how many subscriptions, and the trusted feed readers. |
| `/pups/comment-settings` | **Comments**, with comments on. How many comments wait in your inbox, and the settings of auto-moderation. |
| `/pups/backup-settings` | **Backup**: the links to backup files on other hosts, which lead readers to your new domain if you ever lose this one, and a generator for their content. Also the redirect to a new domain, the former domains of this one, and the former addresses of your feeds, for a move. |
| `/pups/sign-in` | Add and remove passkeys; change or set the password. |
| `/pups/server` | Environment checks, and the last 300 lines of the log. |
| `/.well-known/host-meta.json` | Discovery. If no stored file exists, it is generated with the PUPS link. |
| `/personal-storage.json` | The configuration document. |
| `/.well-known/oauth-authorization-server` | RFC 8414 metadata. |
| `/oauth/authorize` | Authorization and consent screen. |
| `/oauth/token`, `/oauth/revoke` | Token and revocation endpoints. The token endpoint also exchanges access tokens for identity tokens (see [Identity tokens](#identity-tokens)). |
| `/pups/jwks.json` | The public key that checks identity tokens, a JWK Set, linked in `host-meta.json`. |
| `/<path>` | Upload API (`PUT`, `DELETE`) and public reads (`GET`, `HEAD`, ranges, conditional requests) at the domain root, e.g. `/appdata/app.example/feed.json` and `/.well-known/about.md`. With an app's token, `GET` and `HEAD` are fresh reads. `POST` to a feed file adds, changes or deletes an item (see [Feeds](#feeds)). |
| `/pups/host-meta` | `host_meta_endpoint`: apps add, change, remove and order links and set properties. With the scope `profile-links`, they replace the profile's web and profile links, the only ones that may lead to other sites. |
| `/pups/post` | `post_endpoint`, if `PUT`/`DELETE` are blocked or `post_fallback` is set. |
| `/pups/websub` | The WebSub hub of your feeds, while it is on (see [Feeds](#feeds)). |
| `/pups/probe` | Used by the checks: echoes the method and whether the `Authorization` header arrived. |
| `/p/…`, `/index.html`, `/webpup-config.json`, … | webpup's pages and files, while it is installed. |

**Uploads live at the root of the domain**, as with the Cloudflare Worker: an app's file `/appdata/app.example/logo.svg` is at `https://me.example.com/appdata/app.example/logo.svg`. The server's own routes take precedence: `/`, `/oauth/…`, `/pups/…`, `/personal-storage.json`, webpup's URLs while it is installed (`/p/…` and its files), `/.well-known/host-meta.json` and `/.well-known/oauth-authorization-server`. Uploads can never shadow them: scopes allow writes only in `/appdata/<app>/` and the declared well-known paths, and well-known paths may not overlap these routes. The exceptions are `/pups/images/` and `/pups/pages/`, the declared directories for your site's profile images and pages, and the private paths you declare inside `/pups/private/`: no route of PUPS is in them.

**Every change needs a fresh confirmation**: approving an app, removing one, changing the password or a setting. The owner pages share the origin of your domain (same-domain mode), so PUPS never sets a cookie: a script on your website would have no session to abuse. If you have a passkey, `assets/owner.js` asks for it when you submit a form, and the password is not accepted: it is kept for the day you lose your passkeys. Without a passkey, `owner.js` asks for the password in a dialog.

**Lost passkey.** The owner pages offer no way around it. Open `data/state.json` (via FTP or your host's file manager) and empty the list of passkeys under `owner`: `"passkeys": []`. Then you sign in with your password. If you never set one, set `"owner": null` instead: setup runs again with your setup secret, and your apps keep their access.

**Viewing needs one confirmation per page load.** After it, `owner.js` keeps a page session: a signed token in the memory of the open page, never in a cookie or storage, sent in the `PUPS-Session` header. The owner pages then load without a full reload, and moving between them or reloading their content needs no new confirmation. The session ends after 15 minutes without use, an hour after the confirmation, when you reload the page or close the tab, and when your password or passkeys change. The pages are sent with `Cross-Origin-Opener-Policy: same-origin` and can't be framed, so no page of your website can reach into them. Without JavaScript, the pages have a password field, every page view and change asks for it, and passkeys don't work. Failed attempts are rate-limited: after 5 in 15 minutes, you wait 1, 2, 4, … minutes.

### Data

Everything is in `data_dir` (default `data/` next to `index.php`):

```
data/
  state.json                      your credentials, grants, hashed tokens and codes, rate limits
  encryption.json                 whether the feed files say that this server decrypts comments
  identity-key.json               the private key that signs identity tokens (mode 0600, never served)
  identity-log.json               the identity tokens issued in the last 30 days: when, which app, for which site
  identity-cache.json             the public keys of other domains, for checking who reads a restricted feed
  clients.json                    cached client metadata documents
  detected.json                   what the checks found (POST fallback needed or not)
  websub/                         the WebSub hub: settings.json, subscriptions/<feed>/<callback>.json, pending/<feed>.json
  pups.log                        the log (rotated to pups.log.1 at 5 MB)
  files/                          uploads; https://<domain>/x is files/x
    appdata/app.example/…         each app's own folder
    .well-known/about.md          declared well-known files
    feed.json, feed/…             your feeds
    pups/images/…                 your site's profile images
    pups/pages/…                  your site's pages and footer (Markdown)
    .well-known/host-meta.json    host-meta.json, if an app or you created it
  .htaccess, files/.htaccess      deny all web access, switch off script handlers
```

You may edit files by hand, including `host-meta.json`; PUPS reads them fresh on every request. `state.json` contains no usable tokens, only SHA-256 hashes, and your password only as an Argon2id or bcrypt hash. To start over, delete `data/`. Then setup runs again, with the same setup secret.

**Concurrency.** PHP handles requests in parallel. Every change of `state.json` holds an exclusive lock (`flock` on `data/state.lock`) and writes a temp file that is then renamed. That makes code redemption, refresh-token rotation and rate limits atomic. The signing key of identity tokens is made, and their log written, under the same lock. Uploads are written to a temp file first; the precondition check (`If-Match`, `If-None-Match`), the quota check and the rename happen under a second lock. The same goes for every change of `host-meta.json`.

### Log

PUPS logs everything it does to `data/pups.log` (and to the terminal with PHP's built-in server), one line per entry:

- every request: method, URL, status, duration, sizes, user agent, and why it failed;
- every confirmation of the owner, with the action (`approve app`, `view apps page`, `remove app`, …), the method (passkey or password), success or failure, and blocked attempts;
- setup steps, password changes, added and removed passkeys;
- client metadata fetches, with the document;
- authorization requests, approvals (requested and granted scope), denials and rejections;
- code exchanges, refreshes (including grace-period retries and reuse that revoked a grant) and revocations;
- every created, replaced and deleted file, with the app, path, size, type, preconditions and ETags;
- `host-meta.json` requests and writes, apps removed by the owner, rate-limited writes, server errors.

```
2026-11-16T09:12:03.120Z login.ok action="approve app" method=passkey clientId=https://downread.com/oauth/client.json
2026-11-16T09:12:03.122Z authorize.approved clientId=https://downread.com/oauth/client.json requested=write:/appdata/downread.com/ granted=write:/appdata/downread.com/ code=Qm1x8kPa redirectUri=http://127.0.0.1:53682/callback
2026-11-16T09:12:05.410Z file.created client=https://downread.com/oauth/client.json grant=… path=/appdata/downread.com/logos/greenheader3.svg bytes=1843 contentType=image/svg+xml ifNoneMatch=* etag="SfSf…" url=https://me.example.com/appdata/downread.com/logos/greenheader3.svg
```

Passwords and tokens are never logged. Codes and tokens appear as a fingerprint: the first 8 characters of their SHA-256 hash, which is also how their key in `state.json` begins. The server page shows the end of the log, so you can read it without FTP.

## Untrusted input

Client metadata documents, scopes, paths, form fields, headers and `host-meta.json` all come from outside. The rules are those of the Cloudflare Worker and the Bunny Edge Script, following Downread's sanitizer:

- **Encoding.** Every value written into an HTML page is HTML-encoded, in element content and in double-quoted attributes (`htmlspecialchars` with `ENT_QUOTES | ENT_SUBSTITUTE`, so invalid UTF-8 can't break out either). Pages contain no inline script; JSON for `owner.js` is embedded with `<`, `>` and `&` escaped.
- **Sanitizing self-declared text.** `client_name` is shown cleaned up:
  - removed: control characters, invisible characters (zero-width spaces, direction marks, bidi embeddings, overrides and isolates, word joiners, BOM) and the specials block;
  - whitespace collapsed, at most 100 characters;
  - inside `<bdi>`, so it can't reorder the text around it.

  Zero-width joiners stay, for emoji and scripts that need them.
- **Values shown exactly** (paths, scopes, client IDs, rels, error messages, the log) are not altered. Instead, invisible characters and invalid UTF-8 are shown as `\u{202e}`, so a spoofing attempt stays visible.
- **Rejected outright:**
  - invisible characters and invalid UTF-8 in paths, scopes, rels and `host-meta.json` values;
  - `client_id` and redirect URI hosts that aren't plain lowercase DNS names;
  - `client_id`s that aren't in canonical form;
  - `logo_uri`, `client_uri` and redirect URIs with whitespace, quotes, angle brackets or invisible characters.

  hrefs are stored in canonical form (lowercase scheme and host, no default port, percent-encoded).
- **Headers.** Only plain origins enter the consent page's `Content-Security-Policy`. PHP's `header()` refuses line breaks.
- **Forms are parsed by PUPS itself**, not by PHP's `$_POST`: repeated fields (`scope=a&scope=b`) are kept, and `[` in a name has no special meaning.
- **Character sets.** Every form field and query parameter is a single line of valid UTF-8 without control, invisible or specials characters, except the owner's two textareas (moderation criteria, trusted domains), which may have line breaks and tabs. URLs and tokens have no spaces either, OAuth `state` is printable ASCII (RFC 6749). Inbox item ids are the server's own (`m-`, `r-`, `s-` and 16 characters).
- **Items from apps** (kept feeds): ids are single lines of at most 200 characters without control or invisible characters; `title` (500), `summary` (2000) and the dates are single lines, dates must parse, URLs have no whitespace (2048), at most 10 authors and 50 tags; content has no control characters but tabs and line breaks.
- **Paths** are also in Unicode NFC, without characters that look like `.`, `/`, `\` or `:` (such as U+FF0E), without Windows device names (`CON`, `nul.json`), and at most 255 bytes per name.
- **One name per file:** a file or folder that exists with the same name in other upper and lower case can't be written or deleted (`409`), so that a case-insensitive disk can't be used to get past checks of paths.
- **Size limits.** Every string read in has one. Values over it are rejected with `400`, never cut:

  | Input | Limit |
  | --- | --- |
  | URLs: `client_id`, `redirect_uri`, hrefs, `logo_uri`, `client_uri` | 2048 characters |
  | `scope` | 2048 characters, 20 scopes |
  | `state` | 512 characters |
  | Codes, access and refresh tokens | 256 characters (`code_verifier`: 128) |
  | Passwords | 1024 characters |
  | Signed form fields, passkey responses | 16384 characters |
  | Headers read (`Authorization`, `If-Match`, `If-None-Match`, `If-Range`, `Range`, `Content-Type`) | 1024 characters |
  | Paths | 512 bytes decoded, 1536 characters encoded |
  | Any other form field or query parameter | 256 characters; at most 100 repeated values |
  | Form bodies | 64 KB |
  | Client metadata documents | 64 KB; `client_name` 1000 characters (100 shown); 20 redirect URIs |
  | `host_meta_endpoint` bodies | 16 KB; `rel` and `property` 512, `value` 2048, `type` 255 characters |
  | `host-meta.json` read for changes | 1 MB |
  | Uploads | `max_upload_bytes` (and `post_max_size` with the POST fallback) |

  Oversized values on owner pages get an HTML error page; API endpoints answer with JSON.
- **Log.** Values are JSON-quoted with control and invisible characters escaped, so nothing from a request or a fetched document can inject log lines or terminal escape sequences. Values over 4096 bytes are cut.
- **Source files** must not contain literal control or invisible characters ("Trojan Source"); a test checks that.

## Homepage

[webpup](../webpup) is a homepage for your domain: your profile, posts and pages, from the files your apps write through PUPS (feeds, `about.md`, `contact.vcf`, `host-meta.json`). It is a single page that renders them in the visitor's browser, so it changes whenever your apps change these files. pups-php comes with a copy in `webpup/`.

On the page *Homepage* (`/pups/homepage`, also linked from the start page and the end of the setup), you choose:

- **a theme**: webpup's default look or one of its ten themes, each with a preview. A `theme.css` you wrote yourself is kept, as the choice *Your own theme.css*;
- **the theme browser**: a row of all themes at the bottom of the page, where you and your visitors can try them. Off by default.
- **the badge**: a “Running on PUPS” badge at the bottom of the page, linked to [bigwide.net](https://bigwide.net/software/pups/). Off by default.

**Install webpup** copies webpup to the domain's folder (next to `index.php`): `index.html`, `webpups.js`, `webpup.css`, `theme.css` (the theme), `pups-badge.png`, `webpup-config.json`, and `webpup-themes/` while the theme browser is on. **Save** writes them again, with your new choices; your other settings in `webpup-config.json`, such as `embeds`, stay. **Remove webpup** deletes these files, and `/` forwards to the owner pages again.

- `/` and webpup's pretty URLs (`/p/about`, `/p/feed/photos`, …) serve its `index.html`. `.htaccess` lets the web server deliver its script, styles and themes directly; everything else goes through `index.php`.
- **Home page.** `/` can show a Markdown page instead of your feed: add `"homepage": "/index.md"` (any Markdown file on your domain) to `webpup-config.json`, or let an app mark one of your pages in `host-meta.json` (link property `https://bigwide.net/ns/webpup-homepage`). See [webpup's README](../webpup/README.md#home-page).
- **Markdown browsers.** Markdown browsers like [bonBon](https://github.com/scripting/bonBon) don't run webpup's script. For them, `index.html` links the Markdown file that the page shows, with `<link rel="alternate" type="text/markdown" href="…">`: at `/`, the home page (`webpup-config.json`'s, else the one `host-meta.json` marks); at `/p/md/<path>`, that file.
- **Post pages.** Every post has a page of its own, e.g. `/p/feed/post/47` for the post with index 47 of your main feed. PUPS declares these URLs in `host-meta.json`, with the site property `https://bigwide.net/ns/post-url-template` set to `https://me.example.com/p/{feed}/post/{index}`, and removes it again with webpup. PUPS then links new posts of your feeds to their page ([PUPS Feeds, Post URLs](https://github.com/bigwide-net/RFCs/blob/main/PUPS/PUPS-Feeds.md#post-urls)). Apps can't change the property.
- `webpup-config.json` is served with two links that PUPS adds: `settings-url`, where the theme browser tells you to change the theme, and `owner-link`, the **Owner** link to `/pups/` at the very bottom of the page. Set `'webpup_owner_link' => false` in `config.php` to leave that link out.
- An `index.html` of your own takes precedence: PUPS serves it at `/`, never replaces it, and the page *Homepage* asks you to remove or rename it before installing webpup. Without one, the page explains how to put one there (and where images for it go: the files directory, served at `storage_base`).
- webpup is installed only at the domain root, not in a [folder installation](#installing-in-a-folder): it loads its files and your feeds from there.

## Configuration

`config.php` returns an array. Only `origin` and `setup_secret` are required; see `config.example.php`.

| Key | Default | Meaning |
| --- | --- | --- |
| `origin` | (required) | Your domain as an origin, e.g. `https://me.example.com`. It is your identity (`me`); all URLs derive from it. |
| `setup_secret` | (required for setup) | At least 16 characters. Entered once on `/pups/setup`. |
| `data_dir` | `data/` next to `index.php` | Where `state.json`, the log and the uploads live. Outside the web root is better. |
| `base_path` | detected | `''` at the domain root, `'/pups'` in a folder. |
| `max_upload_bytes` | `26214400` | Largest accepted file. |
| `max_storage_bytes` | `0` (none) | Overall quota; writes above it get `507`. |
| `writes_per_minute` | `120` | Writes per minute per grant before `429`; `0` for no limit. |
| `post_fallback` | detected | `true` or `false` to override what the checks found: whether to declare `post_endpoint`. |
| `well_known_paths` | PUPS's list | Declared well-known paths, see below. |
| `profile_type` | none | What kind of site this is ([Site Profiles](https://github.com/bigwide-net/RFCs/blob/main/Identity-and-Access/Site-Profiles.md#profile-types)): `'person'`, `'publication'`, `'organization'`, `'forum'` or `'app'`. PUPS sets the property `https://bigwide.net/ns/profile-type` in `host-meta.json` once, and again when the setting changes; a change you make in the file stays until then. Unset, nothing is written and readers assume `person`. |
| `public_base` | `storage_base` | Base URL for public reads, if they go through another host (a CDN). |
| `mentions` | `true` | Receive mentions of your domain at `/pups/mention` and put them into your inbox. See [Inbox](#inbox). |
| `comments` | `true` | Receive comments on your feeds at `/pups/comments` and put them into your inbox. See [Inbox](#inbox). |
| `webpup_owner_link` | `true` | With webpup as your homepage: end the page with a link to the owner pages. See [Homepage](#homepage). |
| `allow_http` | `false` | Local tests only: accept an `http://` origin. |
| `allow_private_clients` | `false` | Local tests only: fetch client metadata documents from private addresses. Never on a public server (SSRF). |
| `extra_ca` | none | Local tests only: an additional CA certificate (PEM) for fetching client metadata documents, e.g. mkcert's. |

### Well-known paths

By default PUPS declares the list of well-known paths of PUPS, at the domain root:

| Path | Consent screen | Notes |
| --- | --- | --- |
| `/.well-known/following.opml` | the list of people you follow | |
| `/.well-known/about.md` | your profile | may set the properties `https://bigwide.net/ns/name`, `…/title`, `…/summary`, `…/theme-color`, `…/language` and `…/profile-type` |
| `/.well-known/contact.vcf` | your contact details | |
| `/feed.json` | your feed | may register feeds with the rel `https://bigwide.net/ns/feed` |
| `/feed/` | the files of your feed, and your other feeds | may register feeds with the rel `https://bigwide.net/ns/feed` |
| `/pups/images/` | your site's profile images | may set the properties `https://bigwide.net/ns/avatar` and `…/banner`, to the URL of an image in `/pups/images/`, and `…/avatar-shape` (how the avatar is shown, Site Profiles) |
| `/pups/pages/` | your site's pages | may register pages with the rel `https://bigwide.net/ns/pages` (the former `…/webpup-pages` is still accepted, stored as the new one; links stored with it are changed once), with the link properties `…/webpup-hidden` and `…/webpup-homepage`, and set the property `https://bigwide.net/ns/webpup-footer` to the URL of a file in `/pups/pages/` |

The consent screen groups them, with one checkbox per group: `/feed.json`, `/feed/` and `following.opml` under "Manage your feeds", the others under "Manage your profile", and [private paths](#private-areas) under "Read non-public content" or "Manage non-public content". The names in the table appear in the group's details.

In a [folder installation](#installing-in-a-folder) only `/.well-known/` reaches PUPS at the domain root, so the defaults leave out `/feed.json` and `/feed/` there, and `/pups/images/` and `/pups/pages/` stay at `storage_base`.

**If your website already serves `/feed.json` or `/feed/`** (WordPress, for example, serves its RSS feed at `/feed/`), set `well_known_paths` without them. The setting replaces the whole list, e.g.:

```php
'well_known_paths' => [
    ['path' => '/.well-known/about.md', 'url' => 'https://me.example.com/.well-known/about.md',
     'properties' => ['https://bigwide.net/ns/name'], 'description' => 'your profile'],
    ['path' => '/pups/images/', 'url' => 'https://me.example.com/pups/images/',
     'properties' => ['https://bigwide.net/ns/avatar'], 'url_properties' => ['https://bigwide.net/ns/avatar'],
     'description' => "your site's profile images"],
    ['path' => '/pups/pages/', 'url' => 'https://me.example.com/pups/pages/',
     'rels' => ['https://bigwide.net/ns/pages'], 'link_properties' => ['https://bigwide.net/ns/webpup-hidden', 'https://bigwide.net/ns/webpup-homepage'],
     'properties' => ['https://bigwide.net/ns/webpup-footer'], 'url_properties' => ['https://bigwide.net/ns/webpup-footer'],
     'description' => "your site's pages"],
],
```

- **Published** in the configuration document: `path`, `url`, `rels`, `properties` and `link_properties` (properties apps may set on their links).
- **Kept on the server:**
  - `description`: how the details on the consent screen name the path;
  - `single_rels`: rels that allow only one link;
  - `url_properties`: properties whose value must be the URL of one of the app's files.

PUPS rejects what PUPS forbids:

- directories under `/.well-known/`;
- `host-meta`, `webfinger`, `acme-challenge`, `pki-validation` and similar files;
- anything under `/appdata/`;
- paths that overlap the server's endpoints, except `/pups/images/`, `/pups/pages/` and paths inside `/pups/private/`;
- private paths with `url`, `rels`, `properties`, `link_properties`, `url_properties` or `single_rels`.

### Private areas

Two areas hold files that only your apps can read, not the public: drafts, settings, read positions, an inbox.

- **`/appdata/<app>/private/`** is the app's own private folder. Every app has one; its scope `write:/appdata/<app>/` covers it, for reading too. Nothing needs to be configured.
- **`/pups/private/`** holds private files that several apps share, defined by extensions of PUPS. PUPS declares one of them itself: the inbox, `/pups/private/inbox.json` (PUPS Inbox), as long as the built-in receiver is on (see [Inbox](#inbox)). To offer others, add them to `well_known_paths` with `path` and, if you like, `description`, and nothing else: private files have no public URL and can't be linked in `host-meta.json`.

  ```php
  'well_known_paths' => [
      ...Pups\defaultWellKnown('https://me.example.com'),
      ['path' => '/pups/private/drafts/', 'description' => 'your drafts'],
  ],
  ```

  (`defaultWellKnown()` keeps PUPS's list; in a folder installation, pass the base path as the second argument, e.g. `'/pups'`.) Apps then ask for `read:/pups/private/drafts/` to read the files there, or `write:/pups/private/drafts/` to read and write them. The consent screen shows these scopes under "Read non-public content" or "Manage non-public content".

Private files are read with the app's token at `storage_base`, like a fresh read. Without a token PUPS answers `401`, with an invalid one `401`, with a token whose scopes don't cover the path `403`, and only then, if the file is missing, `404`, so the answer never tells anyone else whether a file exists. Every response for a private path carries `Cache-Control: no-store` (`private, no-store` with the file) and `Vary: Authorization`. A `read:` scope never allows writing. The files are in `data_dir` with all the other uploads, which the web server never serves without PUPS. They are not encrypted: whoever runs the hosting can read them.

### Feeds

PUPS keeps your feeds ([PUPS Feeds](https://github.com/bigwide-net/RFCs/blob/main/PUPS/PUPS-Feeds.md)): every feed file in `/feed.json` or `/feed/<name>.json` that carries `"_pups": { "pupsControlled": true }`. Apps send posts one at a time, with `POST` of a JSON Feed item to the feed file, and PUPS does the rest: it gives each post its index and, with webpup, the URL of its page, puts it into the archives `feed.000000.json`, `feed.000001.json`, … in the feed directory, 20 posts each ([JSON Feed Archives](https://github.com/bigwide-net/RFCs/blob/main/Feed-Extensions/JSON-Feed-Archives.md)), and writes the feed file with the newest 30. Edits and deletes work the same way. Every request is done completely under the storage lock, archives first, so posts from several apps never get lost. Apps may also `PUT` the feed file, e.g. to change its title: PUPS compares its items with the ones it had, and adds, changes or deletes posts accordingly. Apps can't write the archives. The configuration document says `"kept_feeds": true`.

A feed you made by hand or with another tool stays untouched until you add the `_pups` marker; then PUPS puts its posts into archives on the next write.

**Real-time updates.** PUPS is a minimal [WebSub](https://www.w3.org/TR/websub/) hub for your kept feeds, on by default (PUPS Feeds "Real-time updates"). Feed files name it in `hubs` and in a `Link` header; archives and comment feeds don't take part. Feed readers subscribe at `/pups/websub`; PUPS verifies each subscription at the reader's callback, and after an app changed a feed, it sends every subscriber an empty `POST`, so that they fetch the feed right away. The pings go out after the response, 10 at a time with curl (one after the other without it); what doesn't fit into a minute continues with the next request. On the page *Feeds* you turn the hub off (PUPS then removes `hubs` from your feed files at once), set how many subscriptions it takes (1000 by default, at most 10,000; further readers get `403` and poll as before), and list the trusted feed readers, whose subscriptions are always accepted: by default Downread, Feedly, Inoreader, Feedbin, NewsBlur, The Old Reader and BazQux, by domain. The callback's domain is what the hub goes by: a `User-Agent` or an IP address can be faked or change, but a subscription only counts once its callback has echoed the hub's random challenge, so nobody can subscribe in the name of another domain. Each callback host gets at most 5 subscriptions per feed, so that not even a trusted domain can fill the hub. The log names the callback host of every subscription (`websub.subscribed`), which shows the domains your readers really use.

**[Restricted feeds](https://github.com/bigwide-net/RFCs/blob/main/Identity-and-Access/Restricted-Feeds.md)** are for small groups, such as a family or friends: the feed file names the domains that may read it, in `"_access": { "level": "restricted", "domains": ["alice.example.com"] }` (at most 100). PUPS then serves the feed, its archives and its comment feeds only to you and these domains, which prove who they are with identity tokens, and to the apps that may write the feed. It marks the feed as `restricted` in `host-meta.json`, leaves it out of WebSub, and takes comments and reactions only from its members. **Their comments are published at once**, without your approval and without auto-moderation; with `"autoApprove": false` in `_access`, they wait in your inbox as usual. A feed file without `_access` can't replace a restricted one (`409`), so an old app doesn't open it by accident; `"level": "public"` does, with everything ever posted. Deleting the feed file deletes its archives and comments too. Archives and comment feeds carry `"_access": { "level": "restricted" }`, without the domains: if the feed file gets lost or damaged, they are only for you, and a new feed file there must say with `_access` what they shall be. Restore the feed file from a backup if you can: a new one starts new archives and replaces the old. PUPS refuses to restrict a feed that links to other archives on this server, e.g. those an app made before (`409`), because it can't protect them. **Images and other media stay public** for everybody who has their URL. The page *Feeds* lists your feeds with their members. Restricting feeds needs PHP's openssl extension.

### Inbox

PUPS has a small built-in receiver. It puts what other sites send you into your **inbox**, a private JSON Feed at `/pups/private/inbox.json` ([PUPS Inbox](https://github.com/bigwide-net/RFCs/blob/main/PUPS/PUPS-Inbox.md)). Your feed reader shows it, if it supports inboxes and you allow it to read non-public content (`read:/pups/private/inbox.json`). Nothing has to be set up, and both parts can be switched off in `config.php` (`mentions`, `comments`).

- **[Mentions](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Mentions.md)**. PUPS adds your mention endpoint, `/pups/mention`, to `host-meta.json`, once: if you remove the link, it stays removed. Kept feed files name it in `_mentions` (Mentions "In the feed"), which the server writes like `hubs`; whatever an app sends there is replaced, and archives and comment feeds don't have it. Other sites then send a webmention whenever a post names `@your.domain`, or answers one of your posts or comments. PUPS fetches the post and checks that it does. Posts may be RSS 2.0, JSON Feed or HTML pages (`h-entry`). A mention whose post is deleted or edited is withdrawn when the site sends it again. Mentions stay for 30 days.
- **Comments** ([Feed Submissions](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md)) on posts in your feeds on this server, and replies to the published comments. The app that publishes a feed opts in: it writes `_submissions` into the feed, with `"url"` set to `/pups/comments` (the configuration document names it as `comment_endpoint`), `"republish": "full"`, `"summary"` or `"no"`, and a `comments` policy; with [pups-client](https://github.com/bigwide-net/pups-client) that is `feed.enableComments()`. With `full` or `summary`, every comment has a *Publish Comment* button: PUPS then publishes it, or with `summary` only the first 150 characters of its plain text with a link to the comment, in the post's comment feed, `/feed/comments/<index>.json`, and counts it in the post's `_source.comments`, which every post of the feed carries, `{ "count": 0, "total": 0 }` until it has comments ([PUPS Feeds "Publishing comments"](https://github.com/bigwide-net/RFCs/blob/main/PUPS/PUPS-Feeds.md#publishing-comments)). A reply to a comment goes into that comment's own comment feed, `/feed/comments/<index>/<comment id>.json`, which the comment's `_source.comments` names; replies can be nested as deep as the policy's `maxDepth` (default 5, at most 10), and `total` counts all levels. Edits of published comments come back for approval; deletes take effect at once. A deleted comment with replies becomes a stub ("This comment was deleted."), so that the replies stay; it disappears with the last one. Only the feed file has `_submissions`: for a comment on a post in an archive, PUPS uses the feed file's, so turning comments on or off applies to all posts ([PUPS Feeds "Receiving comments"](https://github.com/bigwide-net/RFCs/blob/main/PUPS/PUPS-Feeds.md#receiving-comments)). PUPS checks each comment against that policy: title, `minLength`, `maxLength`, `requireSocialSpec`, `allowEdit` and `allowDelete` (`true`, or for how many minutes after publication, e.g. `15`), `maxDepth`, and `commentLimit`, the comments of a post on all levels (default 1000). It also checks the formatting ([Comment HTML](https://github.com/bigwide-net/RFCs/blob/main/HTML/Comment-HTML.md)): the comment's Markdown (rendered like markdown-it: CommonMark with tables and strikethrough, raw HTML as text), else its HTML, else its text, may use only the features that the policy turns on (`allowStyle`, `allowLinks`, `allowCode`, `allowQuote`, `allowImages`, `allowTables`, `allowLists`, `allowHeadlines`; a missing one is off), must be well-formed, and links and images need absolute http(s) URLs. A comment that breaks a rule is rejected with the reason (e.g. `forbidden-element`, *The element &lt;img&gt; is not allowed: this feed doesn't accept images.*), never repaired. The inbox and the comment feed get the normalized HTML, with bare URLs linked if `urlAutoLinking` is on, and the Markdown, if there was any, as `_source.markdown`. Comments stay in the inbox until you approve or dismiss them. Your own comments, from a feed on your domain, skip the inbox and are published at once.
- **[Reactions](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md#reactions)**. A feed that also writes `"reactions": "👍❤️😂"` into `_submissions.policies` takes those emoji as reactions, to its posts and the published comments, also without a `comments` policy. A submission whose text is just one of them (in any skin tone) is a reaction; an empty one takes it back, a longer one is a comment (at least 2 characters). Each socialspec account has one reaction per item, which it can change; the account must be on the host of the author feed. Reactions skip the inbox: PUPS counts them at once in the item's `_reactions`, e.g. `{ "👍": 2, "❤️": 1 }`, and keeps who gave which in `/pups/private/reactions/feed/<index>.json`, which nothing serves. Deleting the item takes its reaction back; deleting a post or comment takes its reactions along.
- **Shares, quotes and links** ([Sharing and Linking](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Sharing-and-Linking.md)). A mention whose post links to one of your posts with `data-feed-href`, in a sharing card or in the text, is a share, quote or link, by the card's classes, and goes into the inbox as such; without such a link it is a reply, as before. PUPS counts them in every kept feed, whatever its `_submissions`, once per sharing post, in the post's `_shares`, e.g. `{ "count": 12 }`, which apps can't set, and keeps the sources in `/pups/private/shares/feed/<index>.json`, which nothing serves. A sharing post that is deleted (`404`/`410`) or no longer links to your post is no longer counted. At 100 sharing posts PUPS stops counting: the count becomes `"100+"` for good ([Feed Submissions "Capped counts"](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md#capped-counts)), and further shares of the post are dropped without an inbox item.
- **Telling people about published comments** ([Mentions](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Mentions.md)). When PUPS publishes a comment, it sends a mention to the author of the comment it answers (their verified socialspec account), and one to every other `@domain` the comment names, at most 20; never to the comment's own author or to you. A commenter who doesn't want to hear about replies writes `_commenting: { "notifyReplies": false }` on their comment ([Feed Submissions](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Feed-Submissions.md)): PUPS publishes the flag with the comment and sends no reply mentions for it, only mentions by name. They can change it later by sending the comment again, even if the feed allows no edits. Approved edits and deletes send the mentions again. PUPS finds each domain's endpoint in its `host-meta.json` and remembers it, or that there is none, for an hour; a delivery that fails with a network error, `5xx` or `429` is tried again for about a day, whenever the queue is worked through.
- **Limits.** The inbox holds at most 100 items, and at most 10 from one site, so that no site can fill it. A new item pushes out the oldest mention; comments are never pushed out, so when 100 comments are waiting, new ones are refused. At most 100 webmentions wait to be checked, at most 5 from one site; senders get `429` beyond that.
- **Encrypted comments** ([Encrypted Submissions](https://github.com/bigwide-net/RFCs/blob/main/Interactions/Encrypted-Submissions.md)). The author of a comment on a restricted feed can publish it encrypted, so that only your server can read it: the key comes with the webmention, as `source_key`. PUPS writes `"encryption": ["A256GCM"]` into the `_submissions` of the feeds whose comments it receives, whatever an app put there, so that apps know that it works; feed files from before get it once, after the update. PUPS decrypts the comment and treats it like any other. It never logs the key, and keeps it only in the queue, until the comment is checked. The status page quotes nothing from the comment, the inbox doesn't link to the encrypted file, and auto-moderation leaves these comments to you unless you allow it. A webmention without the key, or with a wrong one, changes nothing. Unencrypted comments are accepted too. This needs HTTPS and PHP's openssl extension.
- **Auto-moderation**, off by default. On the page *Comments* (`/pups/comment-settings`) you can enter the API key of an OpenAI-compatible chat API (OpenRouter by default, model `openai/gpt-5.4-nano`; both can be changed), your own criteria, a threshold (90 % by default) and a daily limit of tokens in thousands (500 by default, at most 10,000). A model then rates each comment against general rules (spam, scams, illegal and adult content, abuse, personal data) and your criteria; comments rated at least as likely acceptable as the threshold are published at once, all others wait in your inbox with the rating. The published ones are in your inbox too, as replies with the rating and a *Reject Comment* button, which removes the comment from your site after asking, or leaves a stub if it has replies (*Dismiss* only removes it from the inbox); you can turn that off. Encrypted comments are sent to the model only if you check that on the page; otherwise they wait for you. If the API fails or the day's tokens are used up, comments simply wait in your inbox. The settings, with the key, are in `data/moderation.json`.
- **Dismiss and Publish Comment.** Every item has a *Dismiss* button for readers that support [Feed Actions](https://github.com/bigwide-net/RFCs/blob/main/Feed-Extensions/Feed-Actions.md), and a *Dismiss* link for all other readers ([Fallback HTML](https://github.com/bigwide-net/RFCs/blob/main/HTML/Feed-HTML.md#fallback-html)); comments that can be published also have *Publish Comment*, those that auto-moderation published *Reject Comment*, which readers confirm first. The link opens a page with a button; following it dismisses, publishes or rejects nothing. Dismissing such a comment tells its author that it was not approved. Both carry a secret key, which only apps that can read your inbox see.
- **When it is checked.** Every check fetches documents from other servers, so PUPS answers the webmention first (`202` for mentions; `201` with a status page for comments) and does the checks afterwards, in the same PHP process. With PHP-FPM or LiteSpeed it ends the response early; elsewhere the sender gets the full response at once, but the connection stays open until the checks are done. The server page shows which applies. Fetches are limited to 1 MB, 10 seconds, 3 redirects and public addresses, like client metadata documents.
- **One writer.** If another system writes your inbox (its `_inbox.writer` names it), PUPS leaves the file alone and says so on the apps and comments pages. Delete the file to let PUPS write it.

The apps page shows how many mentions are in the inbox, the page *Comments* how many comments.

### Identity tokens

Apps can act as you on other sites ([Identity Tokens](https://github.com/bigwide-net/RFCs/blob/main/Identity-and-Access/Identity-Tokens.md)), e.g. vote in a poll, moderate a group or read a personal feed there, if you grant them the scope `identity-tokens`. The consent screen shows it as an option of its own, "Authenticate you as *your.domain* on other sites", and the grant comes with a refresh token. The configuration document lists the scope in `scopes_supported`, and the RFC 8414 metadata the grant type `urn:ietf:params:oauth:grant-type:token-exchange` and the key set as `jwks_uri`, `<base>/pups/jwks.json`.

- **Token exchange.** When you act, the app sends its access token to `/oauth/token` with that grant type (RFC 8693), `subject_token_type` `urn:ietf:params:oauth:token-type:access_token` and the site as `audience`, one `https` origin such as `https://polls.example.com`. PUPS checks the token like the upload API does, for the app of the request (`invalid_grant`) and the scope (`invalid_scope`); the audience (no path, not even `/`, no `http`, IP address, `localhost`, `*.local`, or several values: `invalid_target`); and that there is no `resource`, `actor_token` or other `requested_token_type` than a JWT (`invalid_request`). It answers with a JWT (RFC 9068) signed with RS256, valid for 60 seconds: `iss` is the issuer, `sub` your `me`, `aud` the site, `client_id` the app, and `jti` a random value. With `scope=read` the app gets a **read token** instead, for fetching personal feeds: the same JWT with `"scope": "read"`, valid for 24 hours, with `scope` in the answer; any other `scope` gets `invalid_scope`. A grant gets at most 60 tokens a minute; more get `429` (`slow_down`, `Retry-After: 60`). Identity tokens are never accepted by the upload API.
- **The link in `host-meta.json`.** Other sites find the key through your domain, not through PUPS: `host-meta.json` has a link with the relation `https://bigwide.net/ns/identity-keys` to the key set, with the issuer as the link property `https://bigwide.net/ns/issuer`. PUPS adds it to a `host-meta.json` that exists already, once, unless it has such a link. No app can add, change or remove a link with this relation. If you remove it, no site accepts tokens for your domain any more; if you point it to another key set, that one signs for your domain.
- **The key.** PUPS makes an RSA key pair of 2048 bits the first time it needs one, with the openssl extension, and keeps it in `data/identity-key.json`, outside the uploads, never served. Its `kid` is the date and a random suffix. `/pups/jwks.json` serves the public key with `Access-Control-Allow-Origin: *` and `Cache-Control: public, max-age=600`. If you think the key has leaked, replace it on the apps page: tokens signed with the old one stop working at once, and other sites see the new one within their cache time.
- **The log.** Every issued token is logged in `data/identity-log.json` for 30 days: the time, the grant, the app, the site, and whether it was a read token. The apps page shows, for each app, where it acted as you, how often and when it last did. When you remove an app, it gets no more tokens.
- **Without the openssl extension** PUPS offers no identity tokens: the scope is not listed and is refused, there is no `jwks_uri` and no link in `host-meta.json`, and `/pups/jwks.json` is `404`.

## How it maps to PUPS

- **OAuth is implemented by hand**, like in the Cloudflare Worker and the Bunny Edge Script: codes are single-use, and a reused code revokes every token issued from it. Refresh tokens rotate, and reuse revokes the grant. The exception is a 60-second grace period, while nothing issued by the replacement has been used. `me` is in every token response.
- **Same-domain mode only.** There is no auth subdomain: typical shared hosting offers no easy way to run one install on two hosts. This matches PUPS's description of the PHP drop-in.
- **Passkeys are verified with the openssl extension**, without a library:
  - CBOR and COSE parsing, ES256 and RS256, and Ed25519 where the sodium extension exists;
  - the signature counter is checked;
  - attestation is not checked (attestation type `none`).

  The relying party ID is the owner's host.
- **Client metadata fetch (SSRF).** A small HTTP client on PHP streams, so cURL isn't needed. It resolves the host itself, refuses non-public addresses (private, loopback, link-local, CGNAT, documentation, multicast, IPv4-mapped), and connects to the address it checked, so DNS rebinding can't get around the check. It verifies the certificate against the host name. Timeout 5 seconds, 64 KB at most, no redirects. Documents are cached for at most 24 hours, and only if `Cache-Control: max-age` allows it.
- **Serving.** PHP serves every upload itself, with:
  - the type of its extension;
  - `nosniff`, `Content-Security-Policy: sandbox`, `Cache-Control: no-cache`, `Vary: Authorization` and CORS;
  - ETags, ranges and conditional requests.

  **Fresh reads:** a `GET` or `HEAD` with `Authorization: Bearer <token>` accepts any valid access token, `identify` included, and checks no scope. It is read from disk like every request, and gets `Cache-Control: private, no-store`. An invalid, expired or revoked token gets `401`, never a public read. The read counts as use of the token, like a write (this matters for the refresh grace period). A token's first use is saved at once; after that, the grant's "last used" time is saved at most once a minute, so reads don't write `state.json` every time. Caches in front of PHP, such as LiteSpeed Cache, a hosting provider's page cache or a CDN, normally pass requests with `Authorization` through; if yours is configured to cache them anyway, exclude them.

  **Private files** (`/appdata/<app>/private/…` and `/pups/private/…`, see [Private areas](#private-areas)) need a token whose `write:` or `read:` scope covers them, checked before PUPS looks for the file. Their paths are compared case-insensitively, in case the disk is: `/APPDATA/app.example/PRIVATE/a.json` is private too.

  Requests with `Service-Worker: script` get `403`. Because PHP sets these headers, PUPS doesn't depend on `mod_headers` or `AddType`. The data folder's `.htaccess` files deny all direct access and switch off script handlers, in case the rewrite to `index.php` ever stops working.
- **ETags** are the SHA-256 of the content for files up to 1 MB. For larger files they are a hash of size, modification time and inode: every write creates a new file, so the inode changes.
- **The POST fallback is automatic.** The setup and server pages test whether `PUT` and `DELETE` reach PHP. If not, the configuration document declares `post_endpoint`, as PUPS suggests for hosts behind a firewall.
- **Revocation** cleans up `host-meta.json` once an app has no grant left: its `/appdata/` links are removed, and its well-known links lose the ownership marker and become yours.

Differences from the Cloudflare Worker:

- the data is in JSON files instead of SQLite;
- uploads are at the domain root instead of `/files/`;
- passkeys can be added and removed after setup;
- there is a server page with checks and the log.

Apps take the base URLs from the configuration document, so either layout works for them.

## Code

The server is in `pups/`; the paths below are relative to it. `tests/` and `scripts/` are for development only.

| File | Contents |
| --- | --- |
| `index.php` | Entry point: checks the PHP version, calls `Pups\run()`. |
| `.htaccess` | Sends every request to `index.php`, except webpup's script, styles and themes; passes the `Authorization` header on. |
| `controller.php` | Routing, error handling, sending responses (`handle()`, `emit()`, `run()`). |
| `handler/discovery.php` | `host-meta.json`, configuration document, RFC 8414 metadata, start page. |
| `handler/oauth.php` | Authorization endpoint with consent screen, token and revocation endpoints, the token exchange for identity tokens, the JWK Set. |
| `handler/files.php` | Upload API, POST fallback, public reads with the sandbox headers. |
| `handler/hostmeta.php` | `host_meta_endpoint` and the cleanup after revocation. |
| `handler/admin.php` | The apps and sign-in pages. |
| `handler/setup.php` | Setup, environment checks, the server page, the probe. |
| `handler/homepage.php` | The homepage: installing and removing webpup, the page *Homepage*, serving `/` and webpup's URLs. |
| `handler/mentions.php` | The built-in receiver: `/pups/mention`, `/pups/comments`, status pages, the queue and the checks. |
| `handler/inbox.php` | Dismissing inbox items: the feed action and the confirmation page. |
| `lib/inbox.php` | The inbox file: writing it under the storage lock, items, limits, the action key. |
| `lib/feeds.php` | Fetching posts with limits; parsing JSON Feed, RSS and HTML pages; finding items in archives. |
| `lib/encrypted.php` | Encrypted submissions: decrypting them, and `encryption` in the feeds' `_submissions`. |
| `lib/comments.php` | Comment feeds (PUPS Feeds "Publishing comments"): publishing approved comments, edits and deletes, the posts' counts. |
| `lib/reactions.php` | Reactions: the policy's emoji, what a submission is, the private records and the counts in `_reactions`. |
| `lib/shares.php` | Shares, quotes and links (Sharing and Linking): the links with `data-feed-href` and their cards, the private records and the counts in `_shares`. |
| `lib/moderation.php` | Auto-moderation of comments: the owner's settings, the model's rating, the daily token limit. |
| `lib/sender.php` | Sending mentions for published comments: whom a comment notifies, `notifyReplies`, discovery in `host-meta.json`, delivery and retries. |
| `lib/commenthtml.php` | Comment HTML: checking a comment against the policy's features with a strict tokenizer, normalizing it, auto-linking. |
| `lib/markdown.php` | Comment Markdown (Comment HTML): CommonMark with tables and strikethrough, rendered like markdown-it. |
| `lib/websub.php` | The WebSub hub: subscriptions, their verification, the pings after a change, the settings of the page *Feeds*. |
| `lib/archive.php` | Kept feeds (PUPS Feeds): `PUT` of a feed file and `POST` of items, the JSON Feed archives, indexes and post URLs. |
| `lib/access.php` | Restricted feeds: the list in `_access`, who may read, the property in `host-meta.json`. |
| `lib/content.php` | Visible text, handles and excerpts of incoming posts. |
| `lib/config.php` | Configuration and well-known path rules. |
| `lib/identity.php` | Identity tokens: the audience and request checks, the signing key, the JWT, the log. |
| `lib/identitycheck.php` | Checking the identity tokens of others (Identity Tokens), with their keys in `data/identity-cache.json`. |
| `lib/state.php` | `state.json`: owner, codes, grants, tokens, refresh rotation, rate limits, all under a lock. |
| `lib/storage.php` | Files on disk: atomic writes, ETags, the storage lock, no symlinks out of the root. |
| `lib/cimd.php` | Client metadata documents, and the HTTP client with SSRF protection. |
| `lib/webauthn.php` | Passkeys: options, registration, assertions, CBOR, COSE. |
| `lib/owner.php` | Owner confirmation with passkey or password, rate-limited and logged. |
| `lib/paths.php`, `lib/filetypes.php` | Path, scope and file type rules. |
| `lib/sanitize.php` | Sanitizing of untrusted values. |
| `lib/http.php`, `lib/html.php` | Request, response, limits, form parsing; page layout. |
| `lib/log.php`, `lib/context.php` | The log; the shared context and the data folder. |
| `assets/owner.css`, `assets/owner.js` | Look of the owner pages (no classes, see the comment at the top), the passkey ceremonies and the page session. Copies from pups-ui. |
| `lib/texts.json` | Texts of the consent screen, the permission lists and the confirmation fieldset (`t()` in `lib/html.php`). A copy from pups-ui. |
| `webpup/` | A build of [webpup](../webpup), which the page *Homepage* installs. |

The stylesheet, the script and `texts.json` are shared with the TypeScript implementations through [pups-ui](../lib/pups-ui). Change them there and run `scripts/sync-ui.sh` to copy them here; a test fails while the copies are out of date. The server itself never needs pups-ui.

`webpup/` is a production build of [webpup](../webpup). After changing webpup, run `scripts/sync-webpup.sh`: it builds webpup and copies the build here.

```sh
php tests/run.php            # all tests; php tests/run.php <filter> for some
```

The tests need no framework. Most of them run requests in-process against a fresh server, with a fake network for client metadata documents and a clock they can move. A software authenticator tests the passkeys.

They cover:

- discovery and consent;
- PKCE, code reuse and expiry;
- refresh rotation, the grace period and reuse detection;
- revocation and scope enforcement;
- identity tokens: the consent group, the link in `host-meta.json`, the token exchange and its refusals, the signature checked with the published key, the rate limit, the log on the apps page, replacing the key, and a server without the openssl extension;
- ETag preconditions, ranges, quota and rate limit;
- path and type rules, serving headers, the POST fallback;
- `host-meta.json` editing and the owner pages;
- setup, passkeys and rate limiting;
- untrusted input and size limits;
- folder installations and persistence;
- auto-moderation: the settings on the page *Comments*, ratings above and below the threshold, the published comments in the inbox with Reject Comment and Dismiss, failures of the model, the daily token limit;
- Comment HTML and Markdown (Comment HTML): the cases that pups-inbox runs with markdown-it (`lib/pups-inbox/test/*-cases.json`, if checked out), the RFC's examples, comments rejected for their formatting;
- comment feeds: `_source.comments` on posts, Publish Comment and Dismiss, edits and deletes of published comments, replies to comments on several levels, the comment limit;
- reactions: counting, changing and removing, refusals, reactions to comments, edits and deletes;
- shares, quotes and links: the card scanner, counting once per source, removal, the limit of 100, edits, replies that stay replies;
- sending mentions for published comments: reply mentions and mentions by name, `notifyReplies`, edits and deletes, retries, remembered endpoints;
- kept feeds: posting, editing and deleting items, archives of 20 and the newest 30 in the feed file, `PUT` of the feed file, handed-over feeds, post URLs, and archives that apps can't write;
- restricted feeds: who reads them, the checks of identity tokens, what stays restricted, also without the feed file, archives, `host-meta.json`, comments, with and without approval, and deleting;
- encrypted comments: the RFC's test vector, invalid files and keys, edits and deletes, webmentions without the key, and what must not show up in logs, status pages and the inbox;
- the inbox: mentions by name and replies (RSS, JSON Feed, HTML, archives, items republished by groups), comments and their rules, edits and deletes, the limits, Dismiss, and another system's inbox. A fake network serves the posts.

`tests/server_test.php` also runs PUPS on PHP's built-in server. That covers the real request and response path: `.htaccess`-style routing, the `Authorization` header, streaming uploads, ranges, `HEAD`, the self-test checks and configuration errors.
