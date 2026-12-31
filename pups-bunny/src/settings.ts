import { isHostName, MENTION_SENDERS_PATH } from 'pups-ui'
import { Store } from './state'
import { Files } from './storage'

/** Environment variables and secrets of the Edge Script (see README). */
export const ENV_KEYS = [
  'OWNER_HOST', 'AUTH_HOST', 'PUBLIC_BASE', 'MAX_UPLOAD_BYTES', 'MAX_STORAGE_BYTES', 'WRITES_PER_MINUTE', 'WELL_KNOWN_PATHS',
  'POST_FALLBACK', 'ORIGIN_URL', 'DEV_ALLOW_HTTP', 'BOOTSTRAP_SECRET', 'RECOVERY_SECRET', 'STORAGE_ZONE', 'STORAGE_HOST', 'STORAGE_ACCESS_KEY', 'DOH_URL',
  'MENTIONS', 'COMMENTS', 'WEBPUP_OWNER_LINK', 'PROFILE_TYPE',
] as const

export interface Env {
  /** The storage zone, created from STORAGE_* by envFrom(). */
  files?: Files
  STORAGE_ZONE?: string
  /** Host of the storage zone's primary region, e.g. storage.bunnycdn.com or de.storage.bunnycdn.com. */
  STORAGE_HOST?: string
  /** The storage zone's password (secret). */
  STORAGE_ACCESS_KEY?: string
  /** DNS-over-HTTPS resolver (JSON API) for the SSRF check of client metadata fetches; "off" disables the check. */
  DOH_URL?: string
  OWNER_HOST?: string
  AUTH_HOST?: string
  PUBLIC_BASE?: string
  MAX_UPLOAD_BYTES?: string
  MAX_STORAGE_BYTES?: string
  WRITES_PER_MINUTE?: string
  WELL_KNOWN_PATHS?: string
  POST_FALLBACK?: string
  /** An existing website behind this server: unknown paths and missing declared files are fetched from here. */
  ORIGIN_URL?: string
  DEV_ALLOW_HTTP?: string
  BOOTSTRAP_SECRET?: string
  /** Set only to recover a lost login (/pups/recover); each value works once. */
  RECOVERY_SECRET?: string
  MENTIONS?: string
  COMMENTS?: string
  WEBPUP_OWNER_LINK?: string
  PROFILE_TYPE?: string
  /** Without a storage zone: the names of the variables with STORAGE in them, for the error page. */
  storageVars?: string[]
  /** Runs work after the response (Bunny.v1.waitUntil, passed in by main.ts). */
  waitUntil?: (work: Promise<unknown>) => void
}

export const SPEC_VERSION = '0.1'
/** The configuration document's `implementation` (PUPS); the version is package.json's (a test checks it). */
export const IMPLEMENTATION = { name: 'pups-bunny', version: '0.1.0' }
/** Link relation of the configuration document in host-meta.json (placeholder, see PUPS). */
export const PUPS_REL = 'https://bigwide.net/ns/personal-storage'
/** Ownership marker property on links that PUPS added for an app. */
export const PUPS_CLIENT_PROP = 'https://bigwide.net/ns/pups#client'
/** The namespace of the bigwide.net properties, the only ones apps may remove from host-meta.json. */
export const BIGWIDE_NS = 'https://bigwide.net/ns/'
export const PUPS_PROP_PREFIX = 'https://bigwide.net/ns/pups#'
/** Links to the site's Markdown pages (Site Profiles "Pages"). */
export const PAGES_REL = 'https://bigwide.net/ns/pages'
/** The former name of PAGES_REL, accepted from apps, declarations and readers until a later version. */
export const LEGACY_PAGES_REL = 'https://bigwide.net/ns/webpup-pages'
/** A rel as PUPS stores it: the former name of a relation as its new one. */
export const currentRel = (rel: string) => rel == LEGACY_PAGES_REL ? PAGES_REL : rel
/** The kind of site (Site Profiles "Profile types"), a top-level property of host-meta.json. Without it, readers assume `person`. */
export const PROFILE_TYPE_PROP = 'https://bigwide.net/ns/profile-type'
export const PROFILE_TYPES = ['person', 'publication', 'organization', 'forum', 'app']
export const CONFIG_PATH = '/personal-storage.json'
export const STORAGE_PREFIX = '/files/'

/**
 * A declared well-known path. `path`, `url`, `rels`, `properties` and `linkProperties` (the
 * properties apps may set on their links) are published in the configuration document; `single_rels` and `url_properties` are server-side knowledge
 * from the bigwide.net list of well-known paths (rels that may have only one link, and
 * properties whose value is a URL).
 */
export interface WellKnownEntry {
  path: string
  url?: string
  rels: string[]
  properties: string[]
  linkProperties: string[]
  singleRels: string[]
  urlProperties: string[]
  /** How the consent screen names the path, e.g. "your feed" (PUPS list of well-known paths). */
  description?: string
}

export interface Settings {
  /** Host of the owner's domain, e.g. `tim.example.com`. */
  ownerHost: string
  /** `https://tim.example.com` */
  ownerOrigin: string
  /** `https://tim.example.com/`, the identity returned as `me`. */
  me: string
  /** Host serving OAuth endpoints and owner pages (owner host in same-domain mode). */
  authHost: string
  issuer: string
  subdomainMode: boolean
  storageBase: string
  publicBase: string
  configUrl: string
  maxUploadBytes: number
  maxStorageBytes: number
  writesPerMinute: number
  wellKnown: WellKnownEntry[]
  postFallback: boolean
  /** ORIGIN_URL without a trailing slash, or undefined. */
  originUrl?: string
  allowHttp: boolean
  /** WebAuthn relying party ID. */
  rpId: string
  /** Receive mentions of the owner (Mentions) at /pups/mention and put them into the inbox. */
  mentions: boolean
  /** Receive comments on the owner's feeds (Feed Submissions) at /pups/comments and put them into the inbox. */
  comments: boolean
  /** With webpup as the homepage: end the page with a link to the owner pages. */
  webpupOwnerLink: boolean
  /** The profile type that PUPS sets in host-meta.json (one of PROFILE_TYPES), or undefined to set none. */
  profileType?: string
}

/** Files under /.well-known/ that may never be declared as well-known paths. */
const FORBIDDEN_WELL_KNOWN = new Set([
  'host-meta', 'host-meta.json', 'webfinger', 'oauth-authorization-server', 'openid-configuration',
  'security.txt', 'change-password', 'oauth-protected-resource', 'did.json', 'nodeinfo',
  'apple-app-site-association', 'assetlinks.json', 'mta-sts.txt', 'openpgpkey',
])

const NS = 'https://bigwide.net/ns/'
/**
 * The only well-known directories under the server's own /pups/: the site's profile images and
 * pages, and paths inside the private area /pups/private/.
 */
const PUPS_DIRS = ['/pups/images/', '/pups/pages/', '/pups/private/']
const PRIVATE_DIR = '/pups/private/'
/** Fields a private entry can't have: private files are never linked and have no public URL. */
const PUBLIC_FIELDS = ['url', 'rels', 'properties', 'link_properties', 'url_properties', 'single_rels']

/** The list of well-known paths (PUPS), served at the domain root, with the consent screen's wording. */
const DEFAULT_WELL_KNOWN = (origin: string) => [
  { path: '/.well-known/following.opml', description: 'the list of people you follow' },
  { path: '/.well-known/about.md', properties: ['name', 'title', 'summary', 'theme-color', 'language', 'profile-type'].map(p => NS + p), description: 'your profile' },
  { path: '/.well-known/contact.vcf', description: 'your contact details' },
  { path: '/feed.json', rels: [`${NS}feed`], description: 'your feed' },
  { path: '/feed/', rels: [`${NS}feed`], description: 'the files of your feed, and your other feeds' },
  { path: '/pups/images/', properties: [`${NS}avatar`, `${NS}avatar-shape`, `${NS}banner`], url_properties: [`${NS}avatar`, `${NS}banner`], description: "your site's profile images" },
  { path: '/pups/pages/', rels: [PAGES_REL], link_properties: [`${NS}webpup-hidden`, `${NS}webpup-homepage`], properties: [`${NS}webpup-footer`], url_properties: [`${NS}webpup-footer`], description: "your site's pages" },
].map(e => ({ ...e, url: origin + e.path }))

const strings = (v: unknown, what: string) => {
  if (v == undefined) return []
  if (!Array.isArray(v) || v.some(x => typeof x != 'string')) throw new Error(`${what} must be an array of strings`)
  return v as string[]
}

/** Declared rels, the former name of a relation counting as its new one. */
const relList = (v: unknown, what: string) => [...new Set(strings(v, what).map(currentRel))]

/** Parses and validates WELL_KNOWN_PATHS. Throws on configuration errors. */
export function parseWellKnown(json: string | undefined, origin: string): WellKnownEntry[] {
  const raw = json?.trim() ? JSON.parse(json) : DEFAULT_WELL_KNOWN(origin)
  if (!Array.isArray(raw)) throw new Error('WELL_KNOWN_PATHS must be a JSON array')
  return raw.map((e: any): WellKnownEntry => {
    const path = e?.path
    if (typeof path != 'string' || !/^\/(?:[A-Za-z0-9\-._~]+\/)*[A-Za-z0-9\-._~]*$/.test(path) || path == '/')
      throw new Error(`Invalid well-known path: ${JSON.stringify(path)}`)
    const segments = path.split('/').slice(1).filter(Boolean)
    if (segments.some(s => s == '.' || s == '..')) throw new Error(`Invalid well-known path: ${path}`)
    if (segments[0] == 'appdata') throw new Error(`Well-known paths can't be under /appdata/: ${path}`)
    if (segments[0] == 'pups' && (!PUPS_DIRS.some(d => path.startsWith(d)) || path == PRIVATE_DIR))
      throw new Error(`/pups/ belongs to the server; only /pups/images/, /pups/pages/ and paths inside ${PRIVATE_DIR} may be declared: ${path}`)
    if (path.startsWith(PRIVATE_DIR) && PUBLIC_FIELDS.some(k => e[k] != undefined))
      throw new Error(`Private paths can't have ${PUBLIC_FIELDS.join(', ')}: ${path}`)
    if (segments[0] == '_pups') throw new Error(`/_pups/ holds the server's own state: ${path}`)
    if (segments[0] == '.well-known') {
      if (path.endsWith('/') || segments.length != 2) throw new Error(`Only single files may be declared under /.well-known/: ${path}`)
      if (FORBIDDEN_WELL_KNOWN.has(segments[1]) || segments[1] == 'acme-challenge') throw new Error(`Forbidden well-known path: ${path}`)
    } else if (segments.some(s => s.startsWith('.'))) throw new Error(`Dot segments are only allowed for /.well-known/ files: ${path}`)
    if (e.url != undefined && (typeof e.url != 'string' || !/^https?:\/\//.test(e.url) || path.endsWith('/') != e.url.endsWith('/')))
      throw new Error(`Invalid url for well-known path ${path}`)
    const properties = strings(e.properties, 'properties')
    const linkProperties = strings(e.link_properties, 'link_properties')
    if ([...properties, ...linkProperties].some(p => p.startsWith(PUPS_PROP_PREFIX))) throw new Error(`PUPS properties can't be declared: ${path}`)
    return {
      path, url: e.url, rels: relList(e.rels, 'rels'), properties, linkProperties,
      singleRels: relList(e.single_rels, 'single_rels'), urlProperties: strings(e.url_properties, 'url_properties'),
      description: typeof e.description == 'string' && e.description.trim() ? e.description.trim().slice(0, 100) : undefined,
    }
  })
}

/** The inbox of PUPS Inbox, which the built-in receiver writes: a private path, so it has nothing but the path. */
export const INBOX_WELL_KNOWN: WellKnownEntry = {
  path: '/pups/private/inbox.json', rels: [], properties: [], linkProperties: [], singleRels: [], urlProperties: [], description: 'your inbox',
}

/** The sites whose forwarded mentions the owner accepts (Mentions "Forwarded mentions"), which the receiver reads. */
export const MENTION_SENDERS_WELL_KNOWN: WellKnownEntry = {
  path: MENTION_SENDERS_PATH, rels: [], properties: [], linkProperties: [], singleRels: [], urlProperties: [],
  description: 'the sites that may forward mentions to you',
}

/** A boolean variable: "true" or "false", or the default if it is empty. */
const bool = (v: string | undefined, dflt: boolean) => v?.trim() ? v.trim() == 'true' : dflt

const num = (v: string | undefined, dflt: number) => {
  const n = Number(v)
  return v?.trim() && Number.isFinite(n) && n >= 0 ? n : dflt
}

/** A strict host name, or a loopback name for development, with an optional port. */
const isOwnerHost = (host: string) => {
  const m = /^(.+?)(?::(\d{1,5}))?$/.exec(host)
  return !!m && (isHostName(m[1]!) || ['localhost', '127.0.0.1', '[::1]'].includes(m[1]!)) && (m[2] == undefined || Number(m[2]) <= 65535)
}

let cache: { key: string; settings: Settings } | undefined

/** Derives the effective settings from the environment and the request URL. */
export function settings(env: Env, url: URL): Settings {
  const allowHttp = env.DEV_ALLOW_HTTP == 'true'
  const scheme = allowHttp ? url.protocol : 'https:'
  const ownerHost = (env.OWNER_HOST?.trim() || url.host).toLowerCase()
  // Without OWNER_HOST, the request's Host header: it becomes the issuer, the passkey rpId and links in host-meta.json.
  if (!isOwnerHost(ownerHost)) throw new Error(`Not a host name: ${JSON.stringify(ownerHost.slice(0, 300))}`)
  const key = `${ownerHost}|${scheme}|${JSON.stringify(env, (k, v) => k == 'files' ? undefined : v)}`
  if (cache?.key == key) return cache.settings

  const authHostVar = env.AUTH_HOST?.trim().toLowerCase()
  if (authHostVar && !env.OWNER_HOST?.trim()) throw new Error('AUTH_HOST requires OWNER_HOST')
  const subdomainMode = !!authHostVar && authHostVar != ownerHost
  const authHost = subdomainMode ? authHostVar! : ownerHost
  const ownerOrigin = `${scheme}//${ownerHost}`
  const issuer = `${scheme}//${authHost}`
  const storageBase = `${ownerOrigin}${STORAGE_PREFIX}`
  let publicBase = env.PUBLIC_BASE?.trim() || storageBase
  if (!publicBase.endsWith('/')) publicBase += '/'
  // One passkey works in both modes when the auth host is a subdomain of the owner's domain.
  const rpId = (subdomainMode && !authHost.endsWith(`.${ownerHost}`) ? authHost : ownerHost).replace(/:\d+$/, '')
  const mentions = bool(env.MENTIONS, true), comments = bool(env.COMMENTS, true)
  const wellKnown = parseWellKnown(env.WELL_KNOWN_PATHS, ownerOrigin)
  const profileType = env.PROFILE_TYPE?.trim() || undefined
  if (profileType && !PROFILE_TYPES.includes(profileType)) throw new Error(`PROFILE_TYPE must be one of ${PROFILE_TYPES.join(', ')}, or empty`)
  // The receiver writes the inbox, so readers must be able to ask for it.
  if ((mentions || comments) && !wellKnown.some(e => e.path == INBOX_WELL_KNOWN.path)) wellKnown.push(INBOX_WELL_KNOWN)
  // The receiver takes forwarded mentions from the sites the owner (or an app) lists.
  if (mentions && !wellKnown.some(e => e.path == MENTION_SENDERS_PATH)) wellKnown.push(MENTION_SENDERS_WELL_KNOWN)
  const s: Settings = {
    ownerHost, ownerOrigin, me: `${ownerOrigin}/`, authHost, issuer, subdomainMode, storageBase, publicBase,
    configUrl: `${ownerOrigin}${CONFIG_PATH}`,
    maxUploadBytes: num(env.MAX_UPLOAD_BYTES, 26214400),
    maxStorageBytes: num(env.MAX_STORAGE_BYTES, 0),
    writesPerMinute: num(env.WRITES_PER_MINUTE, 120),
    wellKnown,
    postFallback: env.POST_FALLBACK == 'true',
    originUrl: env.ORIGIN_URL?.trim().replace(/\/+$/, '') || undefined,
    allowHttp, rpId, mentions, comments,
    webpupOwnerLink: bool(env.WEBPUP_OWNER_LINK, true),
    profileType,
  }
  cache = { key, settings: s }
  return s
}

/** Reads the environment, all variables and secrets of the script: Deno.env on Bunny (and in Deno), process.env in Node. */
export function envFrom(vars: Record<string, string | undefined>): Env {
  const env: Env = Object.fromEntries(ENV_KEYS.map(k => [k, vars[k]]).filter(([, v]) => v != undefined))
  const zone = env.STORAGE_ZONE && env.STORAGE_ACCESS_KEY
    ? { zone: env.STORAGE_ZONE.trim(), key: env.STORAGE_ACCESS_KEY.trim(), host: env.STORAGE_HOST?.trim() || 'storage.bunnycdn.com' }
    : connectedZone(vars)
  if (zone) env.files = new Files(zone.host, zone.zone, zone.key)
  else env.storageVars = Object.keys(vars).filter(k => k.includes('STORAGE')).sort()
  return env
}

/** Hosts of the storage regions (https://docs.bunny.net/storage/typescript-sdk); Falkenstein is storage.bunnycdn.com. */
const REGIONS: Record<string, string> = {
  london: 'uk', newyork: 'ny', losangeles: 'la', singapore: 'sg', stockholm: 'se', saopaulo: 'br', johannesburg: 'jh', sydney: 'syd',
}
export function regionHost(region = '') {
  const r = region.normalize('NFD').toLowerCase().replace(/[^a-z]/g, ''), code = REGIONS[r] ?? r
  return Object.values(REGIONS).includes(code) ? `${code}.storage.bunnycdn.com` : 'storage.bunnycdn.com'
}

/**
 * The storage zone that the dashboard connected to the script ("Bunny Storage" when adding it): Bunny adds its name, region
 * and hostname as variables and its access key as a secret, under names it doesn't document. They are recognized by their
 * endings, among the variables with STORAGE in their name.
 */
export function connectedZone(vars: Record<string, string | undefined>) {
  const find = (re: RegExp) => Object.entries(vars).find(([k, v]) => k.includes('STORAGE') && re.test(k) && !/READ/.test(k) && v?.trim())?.[1]!.trim()
  const zone = find(/(ZONE|ZONE_NAME|STORAGE_NAME)$/), key = find(/(ACCESS_KEY|PASSWORD|API_KEY|SECRET)$/)
  const host = find(/HOST(NAME)?$/)?.replace(/^https?:\/\//, '').replace(/\/.*/, '').toLowerCase()
  return zone && key ? { zone, key, host: host?.endsWith('storage.bunnycdn.com') ? host : regionHost(find(/REGION(_CODE)?$/)) } : undefined
}

const stores = new WeakMap<Files, Store>()

/** The state of this installation, in the storage zone. */
export function store(env: Env): Store {
  const files = env.files!
  let s = stores.get(files)
  if (!s) stores.set(files, s = new Store(files))
  return s
}
