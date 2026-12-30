import { alert, confirmFields, type ConfirmOptions, escapeHtml as h, jsonScript, page, status, time } from './html'
import { type HomepageKind, homepageSummary } from './homepage'
import type { IdentityUse } from './identity-tokens'
import { inboxSection, type InboxSummary, moderationSection, type ModerationView, sendersSection } from './inbox'
import { sanitizeText, visible } from './sanitize'
import { t } from './texts'

/**
 * Owner pages: first-run setup, login (auth subdomain mode only), the apps page, the feeds page, the
 * comments page, the mentions page and the password page. The servers handle the requests and pass in what the pages show.
 */

export const MIN_PASSWORD_LENGTH = 12

/** What every owner page needs to know about the installation. */
export interface OwnerSite {
  ownerHost: string
  /** `https://<owner host>`. */
  ownerOrigin: string
  /** Auth subdomain mode: the owner pages have sessions (PUPS "Deployment modes"). */
  subdomainMode: boolean
  /** The built-in receiver takes comments: the owner pages have a comments page. */
  comments?: boolean
  /** The built-in receiver takes mentions: the owner pages have a mentions page. */
  mentions?: boolean
}

export type OwnerPath = '/pups/apps' | '/pups/homepage' | '/pups/feed-settings' | '/pups/comment-settings' | '/pups/mention-settings' | '/pups/backup-settings' | '/pups/password' | ''

export function ownerNav(site: OwnerSite, current: OwnerPath) {
  const item = (href: string, label: string) =>
    `<li><a href="${href}"${href == (current || '/pups/') ? ' aria-current="page"' : ''}>${label}</a></li>`
  return `<nav aria-label="Owner pages">
<button type="button" aria-expanded="false" aria-controls="owner-links">Menu</button>
<ul id="owner-links">
${item('/pups/', 'Overview')}
${item('/pups/apps', 'Apps')}
${item('/pups/homepage', 'Homepage')}
${item('/pups/feed-settings', 'Feeds')}
${site.comments ? item('/pups/comment-settings', 'Comments') : ''}
${site.mentions ? item('/pups/mention-settings', 'Mentions') : ''}
${item('/pups/backup-settings', 'Backup')}
${item('/pups/password', 'Password')}
${site.subdomainMode ? '<li><form method="post" action="/pups/logout"><button type="submit">Log out</button></form></li>' : ''}
</ul>
</nav>`
}

const sameDomainWarning = (site: OwnerSite) => site.subdomainMode ? '' : `<p role="note">These pages share the origin of your website.
Any other web application on <strong>${h(site.ownerHost)}</strong>, such as a CMS, wiki or comment form, puts your login at risk,
and with it every app where you sign in with your domain. Use an auth subdomain if your domain runs anything but static files.</p>`

const newPasswordFields = (legend: string, required: boolean) => `<fieldset>
<legend>${h(legend)}</legend>
<label>New password (at least ${MIN_PASSWORD_LENGTH} characters)
<input type="password" name="new_password" autocomplete="new-password" minlength="${MIN_PASSWORD_LENGTH}"${required ? ' required' : ''}></label>
<label>Repeat the new password
<input type="password" name="new_password2" autocomplete="new-password" minlength="${MIN_PASSWORD_LENGTH}"${required ? ' required' : ''}></label>
</fieldset>`

// --- Setup -----------------------------------------------------------------------------

/** The authorization request (its query) of the app that started the setup, which goes on after it (PUPS "First-run setup"). */
const authorizeField = (authorize?: string) => authorize ? `<input type="hidden" name="authorize" value="${h(authorize)}">\n` : ''

/**
 * Step 1 of the setup: the bootstrap secret; with `recover`, of the recovery: the recovery secret. With `authorize`, the
 * query of an app's authorization request, it is what the authorization endpoint shows before the setup.
 */
export const secretForm = (site: OwnerSite, error?: string, recover = false, authorize?: string) => recover ? page('Recover', `<h1>Recover your login</h1>
<p>Enter the recovery secret you set as <code>RECOVERY_SECRET</code>. The passkey or password you choose next replaces all your passkeys and your password.</p>
${alert(error)}
<form method="post">
<input type="hidden" name="step" value="secret">
<label>Recovery secret <input type="password" name="secret" autocomplete="off" required></label>
<p><button type="submit">Continue</button></p>
</form>`, { site: site.ownerHost, status: error ? 400 : 200 }) : page(authorize ? t('title.notSetUp') : 'Set up', `${authorize ? `<h1>${h(t('title.notSetUp'))}</h1>
<p>${t('notSetUp.intro', { host: `<strong>${h(site.ownerHost)}</strong>` })}</p>` : '<h1>Set up your Personal Upload Server</h1>'}
<p>Enter the bootstrap secret you chose when you deployed this server. It works only once.</p>
${alert(error)}
<form method="post" action="/pups/setup">
<input type="hidden" name="step" value="secret">
${authorizeField(authorize)}<label>Bootstrap secret <input type="password" name="secret" autocomplete="off" required data-setup-secret></label>
<p><button type="submit">Continue</button></p>
</form>`, { site: site.ownerHost, status: error ? 400 : 200 })

/** Step 2 of the setup: a passkey, a password or both. `token` is the signed setup session, `authorize` as in secretForm(). */
export const credentialForm = (site: OwnerSite, token: string, passkeyCreateOptions: object, error?: string, authorize?: string) =>
  page('Set up', `<h1>Choose how you log in</h1>
<p>We recommend a passkey. You can sign in with your device’s screen lock, fingerprint or face.</p>
${alert(error)}
<form method="post">
<input type="hidden" name="setup" value="${h(token)}">
${authorizeField(authorize)}<input type="hidden" name="passkey_registration" value="">
<fieldset>
<legend>Passkey</legend>
<p><button type="button" data-passkey-create>Register a passkey and finish</button></p>
<p>Want a backup password? Enter it below before registering your passkey. The password only works after all passkeys have been removed.</p>
</fieldset>
${newPasswordFields('Password', false)}
<p><button type="submit">Use a password only</button></p>
${jsonScript('passkey-create-options', passkeyCreateOptions)}
</form>`, { site: site.ownerHost, status: error ? 400 : 200 })

export interface SetupComplete {
  /** The URL of the configuration document. */
  configUrl: string
  issuer: string
  /** Who owns the domain's homepage (homepage.ts). */
  homepage?: HomepageKind
  /** A signed one-time token that lets the welcome page install webpup without another confirmation, while the
   *  domain has no homepage (`setup` step `homepage`). */
  homepageToken?: string
}

/**
 * The welcome page after the setup. It checks in the browser that apps find the server (owner.js, `[data-discovery]`), and
 * asks the one question left: a homepage for the domain (webpup), or none for now.
 */
export const setupCompletePage = (site: OwnerSite, o: SetupComplete) => page('Welcome', `<h1>Welcome to your Personal Upload Server</h1>
<p>Everything is set up. <strong>${h(site.ownerHost)}</strong> is now a home for what you publish: apps can put your posts, photos and
profile on your own domain. Each app asks you the first time, and you decide what it may do.</p>
<p data-discovery="${h(site.ownerOrigin)}/.well-known/host-meta.json" data-config="${h(o.configUrl)}" hidden>Checking that apps can find your server…</p>
${o.homepage == 'none' ? `<h2>Would you like a homepage?</h2>
<p>Right now, visitors of <a href="${h(site.ownerOrigin)}/">${h(site.ownerHost)}</a> see nothing of their own: the address leads to these pages.
PUPS can give your domain a homepage that shows your profile, your posts and your pages, from what your apps publish. It keeps
itself up to date, and you can change its look or remove it at any time.</p>
<form method="post" action="/pups/setup">
<input type="hidden" name="step" value="homepage">
<input type="hidden" name="homepage_token" value="${h(o.homepageToken ?? '')}">
<p><button type="submit">Yes, create my homepage</button> <a href="${h(o.issuer)}/pups/">No, keep it blank for now</a></p>
</form>` : `${o.homepage ? `<h2>Your homepage</h2>
${homepageSummary(site, o.homepage)}
` : ''}<p><a href="${h(o.issuer)}/pups/">Continue</a></p>`}`, { site: site.ownerHost, connectSrc: [site.ownerOrigin, new URL(o.configUrl).origin] })

/** After "Yes, create my homepage" on the welcome page: webpup is installed with its default look. */
export const homepageCreatedPage = (site: OwnerSite, issuer: string) => page('Your homepage', `<h1>Your homepage is ready</h1>
${status(`${site.ownerHost} now has a homepage.`)}
<p>Have a look: <a href="${h(site.ownerOrigin)}/">${h(site.ownerHost)}</a>. It shows your profile, posts and pages as soon as your apps
publish them, so it may look empty at first.</p>
<p>On the page <a href="${h(issuer)}/pups/homepage">Homepage</a> you can choose another look for it, or remove it again.</p>
<p><a href="${h(issuer)}/pups/">Continue</a></p>`, { site: site.ownerHost })

/** After the recovery (/pups/recover): the new passkey or password replaced the old ones. */
export const recoveredPage = (site: OwnerSite, issuer: string) => page('Recovered', `<h1>Recovered</h1>
${status('Your new passkey or password replaced the old ones, and every session ended.')}
<p role="note">Remove the secret <code>RECOVERY_SECRET</code> now. It doesn't work a second time, and nobody should keep a secret that isn't needed.</p>
<p><a href="${h(issuer)}/pups/apps">Manage your apps</a></p>`, { site: site.ownerHost })

// --- Login -----------------------------------------------------------------------------

/** The login page (auth subdomain mode only). `returnTo` must already be checked. */
export const loginPage = (site: OwnerSite, returnTo: string, confirm: ConfirmOptions, error?: string) => page('Log in', `<h1>Log in</h1>
<p>${confirm.passkeyOptions ? 'Use your passkey' : 'Enter your password'} to sign in as the owner of <strong>${h(site.ownerHost)}</strong>.</p>
${alert(error)}
<form method="post" action="/pups/login">
<input type="hidden" name="return_to" value="${h(returnTo)}">
${confirmFields({ ...confirm, inline: true })}
<p><button type="submit">Log in</button></p>
</form>`, { site: site.ownerHost, status: error ? 401 : 200 })

// --- Apps ------------------------------------------------------------------------------

/** Same-domain mode without a page session: the apps page needs a fresh confirmation before it shows anything. */
export const unlockPage = (site: OwnerSite, confirm: ConfirmOptions, error?: string) => page('Your apps', `<h1>Your apps</h1>
<p>Confirm that you are the owner of <strong>${h(site.ownerHost)}</strong> to see the apps that can write to it.</p>
${alert(error)}
<form method="post" data-session>
${confirmFields(confirm)}
<p><button type="submit" name="show" value="1">Show my apps</button></p>
</form>`, { site: site.ownerHost, nav: ownerNav(site, '/pups/apps'), status: error ? 401 : 200 })

export interface AppRow {
  /** The grant's id. */
  id: string
  clientHost: string
  /** Self-declared by the app; sanitized here. */
  clientName?: string | null
  /** HTML of the permissions, from permissionList(). */
  permissions: string
  createdAt: number
  lastUsedAt: number | null
  /** Whether the app can have files in its own directory, which the owner may delete with it. */
  hasFiles: boolean
  /** Where the app acted as the owner with identity tokens, in the last 30 days. */
  identityUses?: IdentityUse[]
}

export interface LinkRow {
  rel: string
  href: string
}

export interface AppsPage {
  apps: AppRow[]
  links: LinkRow[]
  properties: [string, string][]
  /** Why host-meta.json couldn't be read, if it couldn't. */
  hostMetaError?: string
  /** Whether host-meta.json is stored, or the default is served. */
  hostMetaStored: boolean
  /** The storage used; missing if the server doesn't know it. */
  usedBytes?: number
  /** The storage quota; 0 or missing for none. */
  maxBytes?: number
  confirm: ConfirmOptions
  /** What the built-in receiver has put into the inbox, if it is on; the apps page shows the mentions. */
  inbox?: InboxSummary
  /** The key that signs identity tokens, if the server issues them and has made one. */
  signingKey?: { kid: string; createdAt: number }
  message?: string
  error?: string
}

const times = (n: number) => n == 1 ? 'once' : `${n} times`
/** How many of the tokens were read tokens, for reading personal feeds. */
const readsNote = (u: IdentityUse) => !u.reads ? '' : u.reads < u.count ? ` (${times(u.reads)} for reading)` : u.count == 1 ? ', for reading' : ', all for reading'

/** Where an app acted as the owner, under its permissions. */
const identityUsesList = (uses?: IdentityUse[]) => uses?.length ? `<p>Acted as you on other sites in the last 30 days:</p>
<ul>
${uses.map(u => `<li><code>${h(visible(new URL(u.audience).host))}</code>: ${times(u.count)}${readsNote(u)}, last ${time(u.last)}</li>`).join('\n')}
</ul>` : ''

function appRow(a: AppRow): string {
  const name = sanitizeText(a.clientName, 100)
  return `<tr>
<th scope="row">${h(a.clientHost)}${name ? `<br><small>“<bdi>${h(name)}</bdi>” (self-declared)</small>` : ''}</th>
<td>${a.permissions}${identityUsesList(a.identityUses)}</td>
<td>${time(a.createdAt)}</td>
<td>${time(a.lastUsedAt)}</td>
<td>
<button type="submit" name="revoke" value="${h(a.id)}">Remove</button>
${a.hasFiles ? `<button type="submit" name="revoke_delete" value="${h(a.id)}">Remove and delete its files</button>` : ''}
</td>
</tr>`
}

/** The key that signs identity tokens, and the button that replaces it if it may have leaked (Identity Tokens "Keys"). */
const signingKeySection = (k: { kid: string; createdAt: number }) => `<section aria-labelledby="signing-key-heading">
<h2 id="signing-key-heading">Signing key</h2>
<p>Apps that may act as you on other sites get signed proofs from this server. Other sites check them with the key <code>${h(k.kid)}</code>, made ${time(k.createdAt)}.</p>
<p>If you think the key has leaked, replace it. Proofs signed with the old key stop working at once; sites learn the new one within an hour.</p>
<p><button type="submit" name="replace_signing_key" value="1">Replace the signing key</button></p>
</section>`

export function appsPage(site: OwnerSite, o: AppsPage): Response {
  const appsTable = o.apps.length ? `<table>
<thead><tr><th scope="col">App</th><th scope="col">Permissions</th><th scope="col">Approved</th><th scope="col">Last used</th><th scope="col">Actions</th></tr></thead>
<tbody>
${o.apps.map(appRow).join('\n')}
</tbody>
</table>` : '<p>No app has access to your domain.</p>'

  const linksTable = o.links.length ? `<table>
<caption>Links</caption>
<thead><tr><th scope="col">Relation</th><th scope="col">Target</th><th scope="col">Actions</th></tr></thead>
<tbody>
${o.links.map(l => `<tr>
<td><code>${h(visible(l.rel))}</code></td>
<td><code>${h(visible(l.href))}</code></td>
<td><button type="submit" name="remove_link" value="${h(JSON.stringify([l.rel, l.href]))}">Remove</button></td>
</tr>`).join('\n')}
</tbody>
</table>` : ''

  const propsTable = o.properties.length ? `<table>
<caption>Properties</caption>
<thead><tr><th scope="col">Property</th><th scope="col">Value</th><th scope="col">Actions</th></tr></thead>
<tbody>
${o.properties.map(([k, v]) => `<tr>
<td><code>${h(visible(k))}</code></td>
<td>${h(visible(v))}</td>
<td><button type="submit" name="remove_property" value="${h(k)}">Remove</button></td>
</tr>`).join('\n')}
</tbody>
</table>` : ''

  return page('Your apps', `<h1>Apps that can write to ${h(site.ownerHost)}</h1>
${status(o.message)}
${alert(o.error)}
${sameDomainWarning(site)}
<form method="post" data-session>
${confirmFields({ legend: 'Confirm changes', ...o.confirm })}
<p><button type="submit" name="show" value="1" data-view>Reload</button></p>
<section aria-labelledby="apps-heading">
<h2 id="apps-heading">Apps</h2>
<p>Removing an app ends its access at once. The files it stored stay published, unless you delete them too.</p>
${appsTable}
</section>
<section aria-labelledby="host-meta-heading">
<h2 id="host-meta-heading">Discovery file</h2>
<p>Apps can announce their files in <a href="${h(site.ownerOrigin)}/.well-known/host-meta.json">host-meta.json</a>.</p>
${alert(o.hostMetaError)}
${o.hostMetaStored ? '' : '<p>The file has not been stored yet; a default that points to this server is served.</p>'}
${linksTable}
${propsTable}
</section>
${o.inbox?.mentionsOn ? inboxSection({ ...o.inbox, commentsOn: false }) : ''}
${o.signingKey ? signingKeySection(o.signingKey) : ''}
${site.subdomainMode ? `<section aria-labelledby="sessions-heading">
<h2 id="sessions-heading">Sessions</h2>
<p><button type="submit" name="signout_all" value="1">Log out everywhere</button></p>
</section>` : ''}
</form>
${o.usedBytes == undefined ? '' : `<p>Storage used: ${(o.usedBytes / 1048576).toFixed(1)} MiB${o.maxBytes ? ` of ${(o.maxBytes / 1048576).toFixed(0)} MiB` : ''}.</p>`}`,
  { site: site.ownerHost, nav: ownerNav(site, '/pups/apps') })
}

// --- Feeds -----------------------------------------------------------------------------

/** The WebSub hub's settings and subscriptions (pups-feeds' websub.ts), on the feeds page. */
export interface WebSubView {
  enabled: boolean
  /** Numbers, or what a refused form said. */
  max: number | string
  /** The trusted domains, one per line. */
  domains: string
  /** Subscriptions that haven't expired, and how many of them are on trusted domains. */
  total: number
  trusted: number
  maxLimit: number
  maxPerHost: number
}

/** The WebSub section, inside the form of the feeds page; the same as pups-php's websubSection(). */
export function websubSection(o: WebSubView): string {
  const count = o.total == 1 ? '1 subscription' : `${o.total.toLocaleString('en-US')} subscriptions`
  return `<section aria-labelledby="websub-heading">
<h2 id="websub-heading">Real-time updates (WebSub)</h2>
<p>Feed readers usually check your feeds every hour or so. With WebSub, they can subscribe to your feeds instead: this server tells them
as soon as an app has posted, and they fetch the feed right away. Only your feeds take part, not their archives or comment feeds, and no feed that only some can read.</p>
<p>${count} now${o.total ? `, ${o.trusted.toLocaleString('en-US')} of them from trusted feed readers` : ''}.</p>
<label><input type="checkbox" name="websub_enabled" value="1"${o.enabled ? ' checked' : ''}> Tell subscribed feed readers about new posts</label>
<label>At most this many subscriptions
<input type="number" name="websub_max" min="0" max="${o.maxLimit}" step="1" value="${h(String(o.max))}">
<small>Each subscription means one request to a feed reader for every post. Once the limit is reached, further feed readers are turned away, and check your feeds as before.</small></label>
<label>Trusted feed readers
<textarea name="websub_trusted" rows="7" spellcheck="false" autocapitalize="off">${h(o.domains)}</textarea>
<small>Domains, one per line. Subscriptions from these domains and their subdomains are always accepted, also beyond the limit, at most ${o.maxPerHost} per feed and host.
The domain can't be faked: a subscription only counts once the feed reader has confirmed it at its own address.</small></label>
</section>`
}

/** A kept feed on the feeds page: its public URL, the domains that may read it if it is restricted (Restricted Feeds), and its WebSub subscriptions that haven't expired. */
export interface FeedView {
  url: string
  readers?: string[]
  subscribers: number
}

/** Who can read a feed: everyone, or the owner and the members. */
const readersCell = (readers?: string[]) => !readers ? 'Everyone' : !readers.length ? 'Only you'
  : `Only you and:<ul>${[...new Set(readers)].map(d => `<li><a href="https://${h(d)}/">${h(d)}</a></li>`).join('')}</ul>`

/** The list of the kept feeds, with their members; the same as pups-php's feedsSection(). */
export function feedsSection(feeds: FeedView[]): string {
  const rows = feeds.map(f => `<tr><td><a href="${h(f.url)}"><code>${h(f.url)}</code></a></td><td>${readersCell(f.readers)}</td><td>${f.subscribers.toLocaleString('en-US')}</td></tr>`)
  return `<section aria-labelledby="feeds-heading">
<h2 id="feeds-heading">Your feeds</h2>
${feeds.length ? `<table>
<thead><tr><th scope="col">Feed</th><th scope="col">Who can read it</th><th scope="col">WebSub subscribers</th></tr></thead>
<tbody>
${rows.join('\n')}
</tbody>
</table>` : '<p>No app has written a feed yet.</p>'}
</section>`
}

export interface FeedsPage {
  feeds: FeedView[]
  websub: WebSubView
  confirm: ConfirmOptions
  message?: string
  error?: string
}

/** /pups/feed-settings before the owner confirmed (same-domain mode without a page session). */
export const feedsUnlockPage = (site: OwnerSite, confirm: ConfirmOptions, error?: string) => page('Feeds', `<h1>Feeds</h1>
<p>Confirm that you are the owner of <strong>${h(site.ownerHost)}</strong> to change the settings of your feeds.</p>
${alert(error)}
<form method="post" data-session>
${confirmFields(confirm)}
<p><button type="submit" name="show" value="1">Continue</button></p>
</form>`, { site: site.ownerHost, nav: ownerNav(site, '/pups/feed-settings'), status: error ? 401 : 200 })

/** /pups/feed-settings: the kept feeds, and real-time updates (WebSub). */
export const feedsPage = (site: OwnerSite, o: FeedsPage) => page('Feeds', `<h1>Feeds</h1>
${status(o.message)}
${alert(o.error)}
${feedsSection(o.feeds)}
<form method="post" data-session>
${websubSection(o.websub)}
${confirmFields({ legend: 'Confirm changes', ...o.confirm })}
<p><button type="submit" name="save_websub" value="1">Save</button> <button type="submit" name="show" value="1" data-view>Reload</button></p>
</form>`, { site: site.ownerHost, nav: ownerNav(site, '/pups/feed-settings'), status: o.error ? 400 : 200 })

// --- Comments --------------------------------------------------------------------------

export interface CommentsPage {
  /** What the receiver has put into the inbox; the page shows the comments. */
  inbox: InboxSummary
  moderation: ModerationView
  confirm: ConfirmOptions
  message?: string
  error?: string
}

/** /pups/comment-settings before the owner confirmed (same-domain mode without a page session). */
export const commentsUnlockPage = (site: OwnerSite, confirm: ConfirmOptions, error?: string) => page('Comments', `<h1>Comments</h1>
<p>Confirm that you are the owner of <strong>${h(site.ownerHost)}</strong> to change how comments are handled.</p>
${alert(error)}
<form method="post" data-session>
${confirmFields(confirm)}
<p><button type="submit" name="show" value="1">Continue</button></p>
</form>`, { site: site.ownerHost, nav: ownerNav(site, '/pups/comment-settings'), status: error ? 401 : 200 })

/** /pups/comment-settings, with comments on: the comments in the inbox, and auto-moderation. */
export const commentsPage = (site: OwnerSite, o: CommentsPage) => page('Comments', `<h1>Comments</h1>
${status(o.message)}
${alert(o.error)}
<form method="post" data-session>
${inboxSection({ ...o.inbox, mentionsOn: false })}
${moderationSection(o.moderation)}
${confirmFields({ legend: 'Confirm changes', ...o.confirm })}
<p><button type="submit" name="save_moderation" value="1">Save</button> <button type="submit" name="show" value="1" data-view>Reload</button></p>
</form>`, { site: site.ownerHost, nav: ownerNav(site, '/pups/comment-settings'), status: o.error ? 400 : 200 })

// --- Mentions --------------------------------------------------------------------------

export interface MentionsPage {
  /** The hosts in mention-senders.json, whose forwarded mentions the owner accepts. */
  senders: string[]
  /** What the field held, if adding it was refused. */
  host?: string
  confirm: ConfirmOptions
  message?: string
  error?: string
}

/** /pups/mention-settings before the owner confirmed (same-domain mode without a page session). */
export const mentionsUnlockPage = (site: OwnerSite, confirm: ConfirmOptions, error?: string) => page('Mentions', `<h1>Mentions</h1>
<p>Confirm that you are the owner of <strong>${h(site.ownerHost)}</strong> to change how mentions are handled.</p>
${alert(error)}
<form method="post" data-session>
${confirmFields(confirm)}
<p><button type="submit" name="show" value="1">Continue</button></p>
</form>`, { site: site.ownerHost, nav: ownerNav(site, '/pups/mention-settings'), status: error ? 401 : 200 })

/** /pups/mention-settings, with mentions on: the sites that may forward mentions (Mentions "Forwarded mentions"). */
export const mentionsPage = (site: OwnerSite, o: MentionsPage) => page('Mentions', `<h1>Mentions</h1>
${status(o.message)}
${alert(o.error)}
<form method="post" data-session>
${sendersSection(o)}
${confirmFields({ legend: 'Confirm changes', ...o.confirm })}
<p><button type="submit" name="show" value="1" data-view>Reload</button></p>
</form>`, { site: site.ownerHost, nav: ownerNav(site, '/pups/mention-settings'), status: o.error ? 400 : 200 })

// --- Password --------------------------------------------------------------------------

export interface PasswordPage {
  hasPassword: boolean
  /** Passkey request options, if the owner has a passkey: then the password is only kept for the day it is lost. */
  passkeyOptions?: object
  message?: string
  error?: string
}

export function passwordPage(site: OwnerSite, o: PasswordPage): Response {
  const title = o.hasPassword ? 'Change your password' : 'Set a password'
  return page(title, `<h1>${title}</h1>
${o.passkeyOptions ? `<p>You have a passkey: you confirm with it, and the password is not accepted. The password is kept for the day you lose your passkeys.
After they were removed, with the recovery secret (see the README), you log in with it.</p>` : ''}
${status(o.message)}
${alert(o.error)}
<form method="post" data-session>
${newPasswordFields('New password', true)}
${confirmFields({
    passkeyOptions: o.passkeyOptions, hasPassword: o.hasPassword,
    legend: 'Confirm that it is you', passwordLabel: 'Current password',
  })}
<p><button type="submit">${o.hasPassword ? 'Change password' : 'Set password'}</button></p>
</form>`, { site: site.ownerHost, nav: ownerNav(site, '/pups/password'), status: o.error ? 400 : 200 })
}
