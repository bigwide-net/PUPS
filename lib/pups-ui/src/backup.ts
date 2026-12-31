import { alert, confirmFields, type ConfirmOptions, escapeHtml as h, page, status } from './html'
import { type OwnerSite, ownerNav } from './owner'
import { isHostName, visible } from './sanitize'

/**
 * /pups/backup-settings: the backup files of the domain (Site Profiles "Moving to another domain"). A backup file is on
 * another host and says where the profile is; readers remember its address, and find the owner's new domain through it
 * if this one is ever lost. The page keeps the links to the files in host-meta.json, and makes their content.
 * It also has the entries of a move: the redirect of the old domain, and the former domains of the new one, with the
 * former addresses of its feeds.
 */

export const BACKUP_REL = 'https://bigwide.net/ns/backup'
export const PRIMARY_REL = 'https://bigwide.net/ns/primary'
export const FORMER_PROFILE_REL = 'https://bigwide.net/ns/former-profile'
export const REDIRECT_PROFILE_PROP = 'https://bigwide.net/ns/redirect-profile'
export const REPLACES_PROP = 'https://bigwide.net/ns/replaces'
export const MAX_BACKUPS = 10
export const MAX_FORMER_PROFILES = 20
/** Former addresses per feed. */
export const MAX_REPLACED = 10
const FEED_REL = 'https://bigwide.net/ns/feed'

interface Link { rel: string; href?: string; titles?: Record<string, string>; properties?: Record<string, string | null>; [k: string]: unknown }
interface Doc { links?: Link[]; properties?: Record<string, string | null> }

/** The addresses of the backup files in host-meta.json. */
export const backupUrls = (doc: Doc) =>
  (doc.links ?? []).flatMap(l => l?.rel == BACKUP_REL && typeof l.href == 'string' ? [l.href] : [])

/** The former domains in host-meta.json, as `https://<domain>/`. */
export const formerProfiles = (doc: Doc) =>
  (doc.links ?? []).flatMap(l => l?.rel == FORMER_PROFILE_REL && typeof l.href == 'string' ? [l.href] : [])

/** Where the profile redirects to, as `https://<domain>/`. */
export const redirectProfile = (doc: Doc) => doc.properties?.[REDIRECT_PROFILE_PROP] || undefined

/** A feed of host-meta.json, with its former addresses (`replaces`). */
export interface FeedAddresses { url: string; title?: string; replaces: string[] }

const replacesOf = (l: Link) => {
  const v = l.properties?.[REPLACES_PROP]
  return typeof v == 'string' ? v.split(/\s+/).filter(Boolean) : []
}
const feedLinks = (doc: Doc) => (doc.links ?? []).filter(l => l?.rel == FEED_REL && typeof l.href == 'string')

export const feedAddresses = (doc: Doc): FeedAddresses[] =>
  feedLinks(doc).map(l => ({ url: l.href!, title: l.titles?.default ?? Object.values(l.titles ?? {})[0], replaces: replacesOf(l) }))

function setReplaces(l: Link, urls: string[]) {
  const { [REPLACES_PROP]: _, ...properties } = l.properties ?? {}
  if (urls.length) properties[REPLACES_PROP] = urls.join(' ')
  if (Object.keys(properties).length) l.properties = properties
  else delete l.properties
}

/** An origin as people write it: the domain. */
export const domainOf = (origin: string) => origin.replace(/^https:\/\/|\/$/g, '')

const bare = (host: string) => host.replace(/:\d+$/, '').replace(/^www\./, '')

/** The other domain of a move as the owner entered it (a domain, a handle or a URL of it): `https://<domain>/`, or why it can't be one. */
export function moveOrigin(input: string, ownerHost: string): { origin: string } | { error: string } {
  const name = /^(?:https?:\/\/)?([^/?#@:\s]+)\/?$/i.exec(input.trim().replace(/^@+/, ''))?.[1]
  let host = ''
  try {
    host = new URL(`https://${name ?? ''}`).hostname
  } catch { /* not a domain */ }
  if (!isHostName(host) || /\.\d+$/.test(host)) return { error: 'Enter only the domain, such as example.com.' }
  if (bare(host) == bare(ownerHost)) return { error: `Enter another domain than ${ownerHost}.` }
  return { origin: `https://${host}/` }
}

/** The former address of a feed as the owner entered it: its canonical URL, or why it can't be one. */
export function replacedUrl(input: string, ownerHost: string): { url: string } | { error: string } {
  let u: URL | undefined
  try {
    u = new URL(input.trim())
  } catch { /* not a URL */ }
  if (!u || !/^https?:$/.test(u.protocol) || u.username || u.password || u.hash || u.href.length > 2048)
    return { error: 'Enter the full address that the feed had, such as https://old.example.com/feed.json.' }
  if (bare(u.host) == bare(ownerHost)) return { error: `Enter an address on your former domain, not on ${ownerHost}.` }
  return { url: u.href }
}

export const MOVE_ACTIONS = ['add_former', 'remove_former', 'set_redirect', 'remove_redirect', 'add_replaced', 'remove_replaced'] as const
export type MoveAction = typeof MOVE_ACTIONS[number]

/** A change of the former domains, the redirect or the former addresses of a feed: `apply` changes the document, and returns whether it did; `refuse` says why it can't. */
export interface MoveChange { message: string; refuse?: (doc: Doc) => string | undefined; apply: (doc: Doc) => boolean }

/** The `value` of moveChange() in the form of the page. */
export const moveValue = (action: MoveAction, field: (name: string) => string | undefined) => (
  action == 'add_former' ? field('former_domain')
  : action == 'set_redirect' ? field('redirect_domain')
  : action == 'add_replaced' ? `${field('replacing_feed') ?? ''} ${field('replaced_url') ?? ''}`
  : field(action)) ?? ''

/**
 * The change that the owner asks for. `value` is what they entered, or for a removal the stored value. For the former
 * address of a feed, it is the feed's address, a space, and the former one.
 */
export function moveChange(action: MoveAction, value: string, ownerHost: string): MoveChange | { error: string } {
  if (action == 'remove_former') return {
    message: `${domainOf(value)} is no longer a former domain of this profile.`,
    apply: doc => {
      const before = doc.links?.length
      doc.links = doc.links?.filter(l => !(l?.rel == FORMER_PROFILE_REL && l.href == value))
      return doc.links?.length != before
    },
  }
  if (action == 'remove_redirect') return {
    message: 'This profile no longer redirects. Apps that have already followed it stay at the new domain.',
    apply: doc => redirectProfile(doc) != undefined && delete doc.properties![REDIRECT_PROFILE_PROP],
  }
  if (action == 'add_replaced' || action == 'remove_replaced') {
    const [feed = '', ...rest] = value.split(' ')
    const old = rest.join(' '), find = (doc: Doc) => feedLinks(doc).find(l => l.href == feed)
    if (action == 'remove_replaced') return {
      message: `${old} is no longer a former address of ${feed}.`,
      apply: doc => {
        const link = find(doc), urls = link ? replacesOf(link) : []
        if (!urls.includes(old)) return false
        setReplaces(link!, urls.filter(u => u != old))
        return true
      },
    }
    const checked = replacedUrl(old, ownerHost)
    if ('error' in checked) return checked
    const { url } = checked
    return {
      message: `Added. Apps that move people here replace ${url} with ${feed}.`,
      refuse: doc => {
        const link = find(doc), other = feedLinks(doc).find(l => l != link && replacesOf(l).includes(url))
        return !link ? 'Choose one of your feeds.'
          : other ? `${url} is a former address of ${other.href} already. Remove it there first.`
          : replacesOf(link).length >= MAX_REPLACED && !replacesOf(link).includes(url) ? `At most ${MAX_REPLACED} former addresses for each feed. Remove one first.` : undefined
      },
      apply: doc => {
        const link = find(doc)!, urls = replacesOf(link)
        if (urls.includes(url)) return false
        setReplaces(link, [...urls, url])
        return true
      },
    }
  }
  const checked = moveOrigin(value, ownerHost)
  if ('error' in checked) return checked
  const { origin } = checked, domain = domainOf(origin)
  if (action == 'set_redirect') return {
    message: `This profile redirects to ${domain} now. Apps follow once ${domain} names ${ownerHost} as a former domain.`,
    apply: doc => {
      if (redirectProfile(doc) == origin) return false
      doc.properties = { ...doc.properties, [REDIRECT_PROFILE_PROP]: origin }
      return true
    },
  }
  return {
    message: `Added. Apps that follow ${domain} can move here now.`,
    refuse: doc => redirectProfile(doc) == origin ? `This profile redirects to ${domain}. Stop the redirect first, or apps would go in a circle.`
      : formerProfiles(doc).length >= MAX_FORMER_PROFILES && !formerProfiles(doc).includes(origin) ? `At most ${MAX_FORMER_PROFILES} former domains. Remove one first.` : undefined,
    apply: doc => {
      if (formerProfiles(doc).includes(origin)) return false
      doc.links = [...doc.links ?? [], { rel: FORMER_PROFILE_REL, href: origin }]
      return true
    },
  }
}

/** The address of a backup file as the owner entered it: its canonical URL, or why it can't be one. */
export function backupUrl(input: string, ownerHost: string): { url: string } | { error: string } {
  let u: URL
  try {
    u = new URL(input.trim())
  } catch {
    return { error: 'Enter the full address of the backup file, such as https://example.github.io/backup.json.' }
  }
  if (u.protocol != 'https:' || u.username || u.password || u.hash || u.href.length > 2048)
    return { error: 'The address must start with https:// and have no user name, password or #.' }
  const own = ownerHost.replace(/:\d+$/, ''), host = u.hostname.replace(/\.$/, '')
  if (host == own || host.endsWith(`.${own}`))
    return { error: `The backup file must be on another domain: on ${own}, it would be lost together with your domain.` }
  return { url: u.href }
}

/** Links a backup file; returns whether host-meta.json changed (for modifyHostMeta()). */
export function addBackup(doc: Doc, href: string): boolean {
  if (backupUrls(doc).includes(href)) return false
  doc.links = [...doc.links ?? [], { rel: BACKUP_REL, type: 'application/json', href }]
  return true
}

export function removeBackup(doc: Doc, href: string): boolean {
  const before = doc.links?.length
  doc.links = doc.links?.filter(l => !(l?.rel == BACKUP_REL && l.href == href))
  return doc.links?.length != before
}

/** A backup file that says that nothing has happened; owner.js makes the other ones. The same as in pups-php and pups-go. */
export const backupFile = (host: string) =>
  JSON.stringify({ subject: `https://${host}/`, links: [{ rel: PRIMARY_REL, href: `https://${host}/` }] }, null, 2)

/** The files that host-meta.json links, inside the form of the page. */
export const backupSection = (o: { urls: string[]; url?: string }) => `<section aria-labelledby="backup-heading">
<h2 id="backup-heading">Your backup files</h2>
${o.urls.length ? `<table>
<thead><tr><th scope="col">Address</th><th scope="col">Actions</th></tr></thead>
<tbody>
${o.urls.map(u => `<tr>
<td><code>${h(visible(u))}</code></td>
<td><button type="submit" name="remove_backup" value="${h(u)}">Remove</button></td>
</tr>`).join('\n')}
</tbody>
</table>
<p>To change a backup file’s address, add the new one first, and keep the old file and its entry here for a few months.</p>` : '<p>You have no backup file yet.</p>'}
<label>Address of the file
<input type="url" name="backup_url" value="${h(o.url ?? '')}" placeholder="https://example.github.io/backup.json" spellcheck="false">
<small>Put the file online first, on a service that doesn’t depend on your domain, such as GitHub Pages.</small></label>
<p><button type="submit" name="add_backup" value="1">Add</button></p>
</section>`

export interface MoveView {
  /** The former domains and the redirect in host-meta.json. */
  formers: string[]
  redirect?: string
  /** The feeds in host-meta.json. */
  feeds: FeedAddresses[]
  /** What the fields held, if it was refused. */
  former?: string
  newDomain?: string
  feed?: string
  oldFeed?: string
}

/** A feed for the owner: its title and address. */
export const feedLabel = (f: FeedAddresses) => visible(f.title ? `${f.title} (${f.url})` : f.url)

/** The feeds that replace those of a former domain, inside the form of the page. */
const replacesSection = (host: string, o: MoveView) => `<section aria-labelledby="replaces-heading">
<h2 id="replaces-heading">Former addresses of your feeds</h2>
<p>If your feeds were on a former domain, add their old addresses. When people’s apps move to ${h(host)}, they replace the old feeds with the new ones.</p>
${o.feeds.some(f => f.replaces.length) ? `<table>
<thead><tr><th scope="col">Feed</th><th scope="col">Former address</th><th scope="col">Actions</th></tr></thead>
<tbody>
${o.feeds.flatMap(f => f.replaces.map(old => `<tr>
<td>${h(visible(f.title ?? f.url))}</td>
<td><code>${h(visible(old))}</code></td>
<td><button type="submit" name="remove_replaced" value="${h(`${f.url} ${old}`)}">Remove</button></td>
</tr>`)).join('\n')}
</tbody>
</table>
` : ''}${o.feeds.length ? `<label>Feed
<select name="replacing_feed">
${o.feeds.map(f => `<option value="${h(f.url)}"${f.url == o.feed ? ' selected' : ''}>${h(feedLabel(f))}</option>`).join('\n')}
</select></label>
<label>Its former address
<input type="url" name="replaced_url" value="${h(o.oldFeed ?? '')}" placeholder="https://old.example.com/feed.json" spellcheck="false">
<small>Add its domain to the former domains, too: apps ignore the address otherwise.</small></label>
<p><button type="submit" name="add_replaced" value="1">Add</button></p>` : '<p>Your <code>host-meta.json</code> lists no feeds yet. The apps that write your feeds add them.</p>'}
</section>`

/** The entries of a move to or from another domain, inside the form of the page. */
export const moveSections = (host: string, o: MoveView) => `<section aria-labelledby="move-heading">
<h2 id="move-heading">Move to another domain</h2>
${o.redirect ? `<p>This profile redirects to <strong>${h(visible(domainOf(o.redirect)))}</strong>. Keep ${h(host)} for at least a year, so that everybody’s apps notice.</p>
<p><button type="submit" name="remove_redirect" value="1">Stop the redirect</button></p>` : `<p>If you leave ${h(host)} for another domain, the people who follow you can come along. Set up the new domain first, and add
${h(host)} to its former domains: without that, nobody is moved.</p>`}
<label>New domain
<input type="text" name="redirect_domain" value="${h(o.newDomain ?? '')}" placeholder="new.example.com" spellcheck="false" autocapitalize="off">
<small>If you have backup files, change them to the new domain, too. Apps warn your followers if the files and the redirect disagree.</small></label>
<p><button type="submit" name="set_redirect" value="1">Redirect to this domain</button></p>
</section>
<section aria-labelledby="former-heading">
<h2 id="former-heading">Former domains</h2>
${o.formers.length ? `<table>
<thead><tr><th scope="col">Domain</th><th scope="col">Actions</th></tr></thead>
<tbody>
${o.formers.map(f => `<tr>
<td><code>${h(visible(domainOf(f)))}</code></td>
<td><button type="submit" name="remove_former" value="${h(f)}">Remove</button></td>
</tr>`).join('\n')}
</tbody>
</table>` : `<p>Was this profile at another domain before? Add it here to confirm that you moved to ${h(host)}.</p>`}
<label>Former domain
<input type="text" name="former_domain" value="${h(o.former ?? '')}" placeholder="old.example.com" spellcheck="false" autocapitalize="off">
<small>The old domain must redirect here, or its backup file must name ${h(host)}.</small></label>
<p><button type="submit" name="add_former" value="1">Add</button></p>
</section>
${replacesSection(host, o)}`

/** Makes the content of a backup file in the browser (owner.js, `[data-backup-generator]`); without script, the one for now. */
export const backupGenerator = (host: string) => `<section aria-labelledby="generator-heading" data-backup-generator>
<h2 id="generator-heading">Make a backup file</h2>
<p>Save this as a file, for example <code>backup.json</code>, and upload it to the other service.</p>
<label>The domain the file is about
<input type="text" name="subject" value="${h(host)}" spellcheck="false" autocapitalize="off"></label>
<label>Where the profile is now
<input type="text" name="primary" value="${h(host)}" spellcheck="false" autocapitalize="off">
<small>The same domain, as long as you have it. If you lose it, enter your new domain here, and replace the file.</small></label>
<pre data-backup-file>${h(backupFile(host))}</pre>
<p><button type="button" data-backup-copy>Copy</button> <button type="button" data-backup-download>Download</button></p>
<div data-backup-moved hidden>
<p>The new domain must confirm the move, for example under “Former domains” on its Backup page. Its <code>host-meta.json</code> needs this link:</p>
<pre></pre>
</div>
</section>`

export interface BackupPage extends MoveView {
  /** The addresses in host-meta.json. */
  urls: string[]
  /** What the field held, if adding it was refused. */
  url?: string
  confirm: ConfirmOptions
  message?: string
  error?: string
}

/** /pups/backup-settings before the owner confirmed (same-domain mode without a page session). */
export const backupUnlockPage = (site: OwnerSite, confirm: ConfirmOptions, error?: string) => page('Backup', `<h1>Backup</h1>
<p>Confirm that you are the owner of <strong>${h(site.ownerHost)}</strong> to change the backup of your domain.</p>
${alert(error)}
<form method="post" data-session>
${confirmFields(confirm)}
<p><button type="submit" name="show" value="1">Continue</button></p>
</form>`, { site: site.ownerHost, nav: ownerNav(site, '/pups/backup-settings'), status: error ? 401 : 200 })

export const backupPage = (site: OwnerSite, o: BackupPage) => page('Backup', `<h1>Backup</h1>
${status(o.message)}
${alert(o.error)}
<p>If you ever lose <strong>${h(site.ownerHost)}</strong>, a backup file tells the people who follow you where to find you. It is a small file
on another website. Their apps remember its address, so set it up while your domain works: it can’t help anyone who hasn’t seen it before.</p>
<form method="post" data-session>
${/* The first button of a form is the one that Enter presses: not one that removes something. */''}<button type="submit" name="show" value="1" data-view hidden>Reload</button>
${backupSection(o)}
${moveSections(site.ownerHost, o)}
${confirmFields({ legend: 'Confirm changes', ...o.confirm })}
<p><button type="submit" name="show" value="1" data-view>Reload</button></p>
</form>
${backupGenerator(site.ownerHost)}`, { site: site.ownerHost, nav: ownerNav(site, '/pups/backup-settings'), status: o.error ? 400 : 200 })
