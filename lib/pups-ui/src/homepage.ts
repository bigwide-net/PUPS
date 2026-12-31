import { alert, confirmFields, type ConfirmOptions, escapeHtml as h, page, status } from './html'
import { WEBPUP_FILES } from './webpup-files'

/**
 * The homepage of the domain: webpup (the single-page website of a PUPS domain), which the owner installs at
 * /pups/homepage, served at / and /p/*. Without a homepage, / forwards to the owner pages at /pups/. The servers keep
 * the owner's choice (HomepageState) and pass it in; webpup's files come with this package (src/webpup-files.ts,
 * written by scripts/sync-webpup.mjs).
 */

/** The line webpup's index.html carries. */
export const WEBPUP_GENERATOR = '<meta name="generator" content="webpup">'
/** The site property that tells apps the URL of a post's page (PUPS "Site properties", PUPS Feeds items). */
export const POST_URL_TEMPLATE_PROP = 'https://bigwide.net/ns/post-url-template'

/** The page link property that makes a page the site's home page (PUPS "Pages"). */
export const WEBPUP_HOMEPAGE_PROP = 'https://bigwide.net/ns/webpup-homepage'
const PAGES_REL = 'https://bigwide.net/ns/pages'
/** The former name of PAGES_REL (Site Profiles), accepted until a later version. */
const LEGACY_PAGES_REL = 'https://bigwide.net/ns/webpup-pages'

/** What the owner chose on /pups/homepage. Undefined: webpup is not installed. */
export interface HomepageState {
  /** A theme's id, or 'default' for webpup's own look. */
  theme: string
  /** Show all themes at the bottom of the page. */
  themeSelector: boolean
  /** Show the "Running on PUPS" badge in the footer. Missing in settings saved before it existed: off. */
  pupsBadge?: boolean
}

/**
 * Who owns /: webpup, the owner's own index.html (put into the storage by the owner, never by an app: PUPS doesn't accept
 * HTML), an existing website behind this server, or nobody (it forwards to /pups/).
 */
export type HomepageKind = 'webpup' | 'own' | 'website' | 'none'

/** The themes that come with webpup: id → [title, description]. */
export function webpupThemes(): Record<string, [string, string]> {
  const list = JSON.parse(WEBPUP_FILES['/webpup-themes/index.json']?.text ?? '{}').themes
  const out: Record<string, [string, string]> = {}
  for (const t of Array.isArray(list) ? list : [])
    if (typeof t?.id == 'string' && /^[a-z0-9-]+$/.test(t.id) && typeof t.title == 'string')
      out[t.id] = [t.title, typeof t.description == 'string' ? t.description : '']
  return out
}

export const isTheme = (id: string) => id == 'default' || Object.hasOwn(webpupThemes(), id)

/** webpup's post pages: /p/feed/post/12, /p/feed/photos/post/12. */
export const webpupPostUrlTemplate = (ownerOrigin: string) => `${ownerOrigin}/p/{feed}/post/{index}`

const decode = (base64: string) => Uint8Array.from(atob(base64), c => c.charCodeAt(0))
const etags = new Map<string, string>()

/** A file of webpup, revalidated on every use (webpup's files have fixed names). */
async function siteFile(req: Request, type: string, body: string | Uint8Array<ArrayBuffer>): Promise<Response> {
  const key = typeof body == 'string' ? body : ''
  let etag = key ? etags.get(key) : undefined
  if (!etag) {
    const hash = new Uint8Array(await crypto.subtle.digest('SHA-1', typeof body == 'string' ? new TextEncoder().encode(body) : body))
    etag = `"${[...hash.slice(0, 8)].map(b => b.toString(16).padStart(2, '0')).join('')}"`
    if (key && etags.size < 100) etags.set(key, etag)
  }
  const headers = {
    'content-type': type.startsWith('image/') ? type : `${type}; charset=utf-8`, 'cache-control': 'no-cache', etag, 'x-content-type-options': 'nosniff',
  }
  if (req.headers.get('if-none-match') == etag) return new Response(null, { status: 304, headers })
  return new Response(req.method == 'HEAD' ? null : body, { headers })
}

export interface WebpupOptions {
  /** Where the theme browser tells the owner to change the theme: the URL of /pups/homepage. */
  settingsUrl: string
  /** The link to the owner pages at the bottom of the page, if any: the URL of /pups/. */
  ownerLink?: string
  /** The owner's origin, e.g. https://tim.example.com: index.html links the Markdown file that a URL shows (markdownTwin). */
  ownerOrigin?: string
  /** host-meta.json, parsed: the page link marked as the home page is the Markdown file of /. */
  hostMeta?: () => Promise<unknown>
}

/** A path of a Markdown file of the site, as webpup shows them: absolute, .md or .markdown, no dot segments. */
const isMarkdownPath = (path: string | null | undefined): path is string =>
  !!path && /^\/(?![/\\])/.test(path) && /\.(md|markdown)$/i.test(path) && !/[\x00-\x1f\x7f\\?#]/.test(path)
  && !path.split('/').some(seg => seg == '.' || seg == '..')

/**
 * The URL of the Markdown file that a webpup URL shows: for / (and /index.html without ?show) the page that host-meta.json
 * marks as the home page; for /p/md/<path> (?show=md&path=<path>), that file. index.html links it, for Markdown browsers
 * like bonBon (github.com/scripting/bonBon), which don't run webpup's script.
 */
async function markdownTwin(req: Request, path: string, o: WebpupOptions): Promise<string | undefined> {
  if (!o.ownerOrigin) return
  const q = new URL(req.url).searchParams
  const show = q.get('show')
  let file: string | null
  if (path.startsWith('/p/md/'))
    try {
      file = decodeURIComponent(path.slice(5))
    } catch {
      return
    }
  else if (path == '/index.html' && show == 'md') file = q.get('path')?.slice(0, 513) ?? null
  else if ((path == '/' || path == '/index.html' || path == '/p/') && show == null) {
    const doc = await o.hostMeta?.().catch(() => undefined) as { links?: unknown } | undefined
    const marked = (link: any) => (link?.rel == PAGES_REL || link?.rel == LEGACY_PAGES_REL) && typeof link.href == 'string'
      && String(typeof link.properties?.[WEBPUP_HOMEPAGE_PROP] == 'string' ? link.properties[WEBPUP_HOMEPAGE_PROP] : '').trim().toLowerCase() == 'true'
    const href: string | undefined = (Array.isArray(doc?.links) ? doc.links : []).find(marked)?.href
    return href?.startsWith(`${o.ownerOrigin}/`) ? href : undefined
  } else return
  return file != null && file.length <= 512 && isMarkdownPath(file) ? o.ownerOrigin + file.split('/').map(encodeURIComponent).join('/') : undefined
}

/**
 * GET / and webpup's URLs while it is installed: index.html for / and /p/* (webpup's pretty URLs), its script and
 * styles, the theme, the themes of the theme browser, and webpup-config.json with the links PUPS adds. Undefined for
 * any other path.
 */
export async function webpupResponse(req: Request, path: string, state: HomepageState, o: WebpupOptions): Promise<Response | undefined> {
  if (req.method != 'GET' && req.method != 'HEAD') return
  const file = (name: string) => WEBPUP_FILES[name]
  if (path == '/' || path == '/index.html' || path.startsWith('/p/')) {
    const twin = await markdownTwin(req, path, o)
    const html = file('/index.html')!.text!
    return siteFile(req, 'text/html', twin ? html.replace('</head>', `<link rel="alternate" type="text/markdown" href="${h(twin)}">\n</head>`) : html)
  }
  if (path == '/webpups.js' || path == '/webpup.css') return siteFile(req, file(path)!.type, file(path)!.text!)
  if (path == '/pups-badge.png') return siteFile(req, file(path)!.type, decode(file(path)!.base64!))
  if (path == '/theme.css')
    return siteFile(req, 'text/css', `/* webpup theme: ${state.theme}. Installed by PUPS; choose another one at ${o.settingsUrl} */\n` +
      (state.theme == 'default' ? '' : file(`/webpup-themes/${state.theme}.css`)?.text ?? ''))
  if (path == '/webpup-config.json')
    return siteFile(req, 'application/json', JSON.stringify({
      'theme-selector': state.themeSelector, 'pups-badge': !!state.pupsBadge, 'settings-url': o.settingsUrl, ...o.ownerLink && { 'owner-link': o.ownerLink },
    }, null, 2) + '\n')
  const theme = file(path)
  if (state.themeSelector && /^\/webpup-themes\/([a-z0-9-]+\.(css|jpg)|index\.json)$/.test(path) && theme)
    return siteFile(req, theme.type, theme.base64 ? decode(theme.base64) : theme.text!)
}

/** GET / and /index.html while the owner has an index.html of their own: that file, revalidated on every request. */
export const ownHomepageResponse = (req: Request, html: string) => siteFile(req, 'text/html', html)

/** /pups/assets/themes/<id>.jpg: the theme thumbnails for the homepage page. */
export function themeThumbnail(name: string): Response | undefined {
  const f = /^[a-z0-9-]+$/.test(name) ? WEBPUP_FILES[`/webpup-themes/${name}.jpg`] : undefined
  return f?.base64 ? new Response(decode(f.base64), {
    headers: { 'content-type': 'image/jpeg', 'cache-control': 'public, max-age=86400', 'x-content-type-options': 'nosniff' },
  }) : undefined
}

// --- Pages ---------------------------------------------------------------------------------

export interface HomepageSite {
  ownerHost: string
  ownerOrigin: string
  /** The built-in receiver takes comments: the owner pages have a comments page. */
  comments?: boolean
  mentions?: boolean
}

/** A line about the homepage, for the start page and the end of the setup. */
export function homepageSummary(site: HomepageSite, kind: HomepageKind): string {
  const home = `${h(site.ownerOrigin)}/`
  return kind == 'webpup' ? `<p>Your homepage is <a href="${home}">webpup</a>. <a href="/pups/homepage">Change its theme, or remove it</a>.</p>`
    : kind == 'own' ? `<p>Your homepage is your own <a href="${home}"><code>index.html</code></a>.</p>`
    : kind == 'website' ? `<p>Your homepage is your own website at <a href="${home}">${h(site.ownerHost)}</a>, behind this server.</p>`
    : `<p>Your domain has no homepage yet: <a href="${home}">${h(site.ownerHost)}</a> forwards to these pages. <a href="/pups/homepage">Install webpup</a>,
a homepage that shows your profile, posts and pages from the files your apps write.</p>`
}

const INTRO = `<p>webpup is a homepage for your domain. It shows your profile, your posts and your pages: the files your apps write
through PUPS, like your feeds, <code>about.md</code> and <code>contact.vcf</code>. It runs in your visitors’ browsers, and changes
when your apps change these files.</p>`

export interface HomepagePage {
  kind: HomepageKind
  state?: HomepageState
  confirm: ConfirmOptions
  nav: string
  message?: string
  error?: string
  /** Where the owner puts an index.html of their own (HTML, completes "put a file index.html into …"). Without, the page doesn't offer it. */
  ownIndex?: string
  /** How to put an existing website behind this server (HTML, a sentence or more). */
  website?: string
}

/** The section about a homepage of the owner's own, below webpup's settings. */
const ownSection = (site: HomepageSite, o: HomepagePage) => o.ownIndex ? `
<h2>Your own page</h2>
<p>Instead of webpup, your domain can show a page that you made yourself: put a file <code>index.html</code> into ${o.ownIndex}.
From then on it is your homepage${o.kind == 'webpup' ? ', in place of webpup' : ''}; delete the file to come back here. Apps can't write it:
PUPS never accepts HTML from apps.</p>
<p>Put styles and scripts into the file itself. Images that you put next to it are at <code>${h(site.ownerOrigin)}/files/</code>
followed by their name, e.g. <code>/files/me.jpg</code>.</p>${o.website ? `
<p>A website that you already have elsewhere can be your homepage, too: ${o.website}</p>` : ''}` : ''

/** /pups/homepage before the owner confirmed (same-domain mode without a page session). */
export const homepageUnlockPage = (site: HomepageSite, confirm: ConfirmOptions, nav: string, error?: string) => page('Homepage', `<h1>Homepage</h1>
<p>Confirm that you are the owner of <strong>${h(site.ownerHost)}</strong> to change the homepage of your domain.</p>
${alert(error)}
<form method="post" data-session>
${confirmFields(confirm)}
<p><button type="submit" name="show" value="1">Continue</button></p>
</form>`, { site: site.ownerHost, nav, status: error ? 401 : 200 })

/** /pups/homepage: install webpup, choose its theme and the theme browser, or remove it. */
export function homepagePage(site: HomepageSite, o: HomepagePage): Response {
  const opts = { site: site.ownerHost, nav: o.nav, status: o.error ? 400 : 200 }
  const home = `${h(site.ownerOrigin)}/`
  if (o.kind == 'website')
    return page('Homepage', `<h1>Homepage</h1>\n${status(o.message)}\n${INTRO}
<p>Your domain already has its own website, behind this server. To use webpup instead, turn off the forwarding to that website in the server's configuration.</p>`, opts)
  if (o.kind == 'own')
    return page('Homepage', `<h1>Homepage</h1>\n${status(o.message)}\n${INTRO}
<p>Your homepage is your own <a href="${home}"><code>index.html</code></a>${o.ownIndex ? `, in ${o.ownIndex}` : ''}. To use webpup instead, delete that file.</p>`, opts)
  const installed = o.kind == 'webpup'
  const current = o.state?.theme ?? 'default'
  const themes: Record<string, [string, string]> = { default: ['Default', 'webpup’s own look, light or dark like the visitor’s system'], ...webpupThemes() }
  const choices = Object.entries(themes).map(([id, [title, description]]) => `<label><input type="radio" name="theme" value="${h(id)}"${id == current ? ' checked' : ''}> ` +
    `<img src="/pups/assets/themes/${h(id)}.jpg" alt="" width="100" height="70"> <span><strong>${h(title)}</strong><br><small>${h(description)}</small></span></label>`)
  return page('Homepage', `<h1>Homepage</h1>
${status(o.message)}${alert(o.error)}
${INTRO}
${installed ? `<p>webpup is the homepage of <a href="${home}">${h(site.ownerHost)}</a>. Every post has a page of its own on it, and apps that
write your feeds link new posts to it: <code>host-meta.json</code> tells them the address, <code>${h(webpupPostUrlTemplate(site.ownerOrigin))}</code>.</p>`
    : `<p>Your domain has no homepage yet: <a href="${home}">${h(site.ownerHost)}</a> forwards to these pages.</p>`}
<form method="post" data-session>
<fieldset>
<legend>Theme</legend>
${choices.join('\n')}
</fieldset>
<fieldset>
<legend>Theme browser</legend>
<label><input type="checkbox" name="theme_selector" value="1"${o.state?.themeSelector ? ' checked' : ''}> <span>Show all themes at the bottom of the page,
so that you and your visitors can try them</span></label>
</fieldset>
<fieldset>
<legend>Badge</legend>
<label><input type="checkbox" name="pups_badge" value="1"${o.state?.pupsBadge ? ' checked' : ''}> <span>Show the “Running on PUPS” badge at the bottom of the page</span></label>
</fieldset>
${confirmFields(o.confirm)}
<p><button type="submit" name="webpup" value="install">${installed ? 'Save' : 'Install webpup'}</button>${installed ? ' <button type="submit" name="webpup" value="remove">Remove webpup</button>' : ''}</p>
</form>${ownSection(site, o)}`, opts)
}

export interface StartPage {
  hasOwner: boolean
  homepage: HomepageKind
  /** The URL of the configuration document. */
  configUrl: string
  nav: string
}

/** The start page of the owner pages, /pups/ (/ forwards here while the domain has no homepage). */
export const startPage = (site: HomepageSite, o: StartPage) => page(`Personal Upload Server for ${site.ownerHost}`, `<section data-overview>
<small>Personal Upload Server</small>
<h1>${h(site.ownerHost)}</h1>
<p>Allow Big Wide apps to upload files to your domain.</p>
</section>
${o.hasOwner ? '' : '<p role="note">This server has no owner yet. <a href="/pups/setup">Set it up</a>.</p>'}
<h2>Manage your site</h2>
<ul data-shortcuts>
<li><a href="/pups/apps"><strong>Your apps</strong>See which apps have access and remove any you no longer use.</a></li>
<li><a href="/pups/homepage"><strong>Homepage</strong>Choose what visitors see and customize your theme.</a></li>
<li><a href="/pups/feed-settings"><strong>Feeds</strong>Send updates to feed readers when you publish.</a></li>
${site.comments ? '<li><a href="/pups/comment-settings"><strong>Comments</strong>Review new comments and set up automatic moderation.</a></li>' : ''}
${site.mentions ? '<li><a href="/pups/mention-settings"><strong>Mentions</strong>Choose which sites can forward mentions to you.</a></li>' : ''}
<li><a href="/pups/backup-settings"><strong>Backup</strong>Make sure people find you if you move to another domain, or ever lose yours.</a></li>
</ul>
${o.hasOwner ? homepageSummary(site, o.homepage) : ''}
<details data-discovery-links>
<summary>Server discovery</summary>
<ul>
<li><a href="${h(site.ownerOrigin)}/.well-known/host-meta.json">/.well-known/host-meta.json</a></li>
<li><a href="${h(o.configUrl)}">${h(o.configUrl)}</a></li>
<li><a href="/.well-known/oauth-authorization-server">OAuth metadata</a></li>
</ul>
</details>`, { site: site.ownerHost, nav: o.nav })
