import { alert, confirmFields, type ConfirmOptions, escapeHtml as h, page, status } from './html'
import { type OwnerSite, ownerNav } from './owner'
import { visible } from './sanitize'

/**
 * /pups/backup-settings: the backup files of the domain (Site Profiles "Moving to another domain"). A backup file is on
 * another host and says where the profile is; readers remember its address, and find the owner's new domain through it
 * if this one is ever lost. The page keeps the links to the files in host-meta.json, and makes their content.
 */

export const BACKUP_REL = 'https://bigwide.net/ns/backup'
export const PRIMARY_REL = 'https://bigwide.net/ns/primary'
export const FORMER_PROFILE_REL = 'https://bigwide.net/ns/former-profile'
export const REDIRECT_PROFILE_PROP = 'https://bigwide.net/ns/redirect-profile'
export const REPLACES_PROP = 'https://bigwide.net/ns/replaces'
export const MAX_BACKUPS = 10

interface Doc { links?: { rel: string; href?: string; [k: string]: unknown }[] }

/** The addresses of the backup files in host-meta.json. */
export const backupUrls = (doc: Doc) =>
  (doc.links ?? []).flatMap(l => l?.rel == BACKUP_REL && typeof l.href == 'string' ? [l.href] : [])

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
<p>The new domain must confirm the move. Its <code>host-meta.json</code> needs this link:</p>
<pre></pre>
</div>
</section>`

export interface BackupPage {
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
${backupSection(o)}
${confirmFields({ legend: 'Confirm changes', ...o.confirm })}
<p><button type="submit" name="show" value="1" data-view>Reload</button></p>
</form>
${backupGenerator(site.ownerHost)}`, { site: site.ownerHost, nav: ownerNav(site, '/pups/backup-settings'), status: o.error ? 400 : 200 })
