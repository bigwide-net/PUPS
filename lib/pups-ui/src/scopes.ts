import { escapeHtml as h } from './html'
import { visible } from './sanitize'
import { t } from './texts'

/**
 * Is a normalized path (or scope prefix) private (PUPS "Private areas")? Paths in /pups/private/
 * and in an app's /appdata/<client-host>/private/. Case-insensitive: on a case-insensitive disk,
 * /APPDATA/x/PRIVATE/a.json is the same file.
 */
export const isPrivate = (path: string) => /^\/(pups\/private\/|appdata\/[^/]+\/private\/[^/])/i.test(path)

/** A declared well-known path, as far as the owner pages need it. */
export interface WellKnownView {
  path: string
  rels: string[]
  properties: string[]
  /** How the consent screen names the path, e.g. "your feed". */
  description?: string
}

/** A scope that covers paths: a write scope, or a read scope for a private path. */
export type PathScopeView = { kind: 'write' | 'read'; prefix: string; wellKnown?: WellKnownView }
/**
 * A parsed scope. Without `wellKnown`, a path scope is the app's own directory. `identity-tokens` lets the app act as the
 * owner on other sites (Identity Tokens), `profile-links` edit the links of the profile (PUPS "Profile links").
 */
export type ScopeView = { kind: 'identify' } | { kind: 'identity-tokens' } | { kind: 'profile-links' } | PathScopeView

const FEED_PATHS = ['/feed.json', '/feed/', '/.well-known/following.opml']
/** The groups with path scopes, in the order of the consent screen. */
const PATH_GROUPS = ['appdata', 'feeds', 'profile', 'private'] as const

/** The consent screen's group of a scope (PUPS "Consent", Identity Tokens "Scope and consent"). */
export const scopeGroup = (sc: ScopeView) => sc.kind == 'identify' ? 'identity' : sc.kind == 'identity-tokens' ? 'actAs' : sc.kind == 'profile-links' ? 'links' : !sc.wellKnown ? 'appdata'
  : isPrivate(sc.wellKnown.path) ? 'private' : FEED_PATHS.includes(sc.wellKnown.path) ? 'feeds' : 'profile'

/** The group of `profile-links`, after the path groups. */
const linksLabel = () => t('group.links')
const linksDetails = () => details(`<p>${t('details.links')}</p>\n`)

/** The group of `identity-tokens`, after the path groups, with what it means in its details. */
const actAsLabel = () => t('group.actAs')
const actAsDetails = () => details(`<p>${t('details.actAs')}</p>\n`)

/** What a scope covers, for the details of its group. In /pups/private/, also what the app may do there. */
function scopeItem(sc: PathScopeView): string {
  const code = `<code>${h(visible(sc.prefix))}</code>`, e = sc.wellKnown
  if (!e) return t('scope.ownFolder', { path: code })
  const what = sc.prefix == e.path && e.description ? t('scope.named', { name: h(visible(e.description)), path: code })
    : sc.prefix.endsWith('/') ? t('scope.filesUnder', { path: code }) : code
  return !isPrivate(e.path) ? what : t(sc.kind == 'read' ? 'scope.read' : 'scope.readWrite', { what })
}

/** Scopes by their consent screen group, in the order of the scopes. */
function groupScopes(scopes: Iterable<[string, ScopeView]>) {
  const groups = new Map<string, [string, ScopeView][]>()
  for (const [str, sc] of scopes) groups.set(scopeGroup(sc), [...groups.get(scopeGroup(sc)) ?? [], [str, sc]])
  return groups
}

/** A group's name. Private data that the app may only read is "read", not "manage". */
const groupLabel = (g: typeof PATH_GROUPS[number], scopes: PathScopeView[]) =>
  t(g == 'private' && scopes.every(sc => sc.kind == 'read') ? 'group.privateRead' : `group.${g}`)

/** What a group of scopes covers, and the rels and properties they allow. */
function groupBody(g: string, scopes: PathScopeView[]): string {
  const list = (xs: string[]) => [...new Set(xs)].map(x => `<code>${h(visible(x))}</code>`).join(', ')
  // Rels and properties come with a scope for the whole declared path.
  const whole = scopes.filter(sc => sc.prefix == sc.wellKnown?.path).map(sc => sc.wellKnown!)
  const rels = whole.flatMap(e => e.rels), props = whole.flatMap(e => e.properties)
  return `${g == 'private' ? '' : `<p>${t('details.write')}</p>\n`}<ul>
${scopes.map(sc => `<li>${scopeItem(sc)}</li>`).join('\n')}
</ul>
${rels.length ? `<p>${t('details.rels', { list: list(rels) })}</p>\n` : ''}${
    props.length ? `<p>${t('details.properties', { list: list(props) })}</p>\n` : ''}`
}

const details = (body: string) => `<details>\n<summary>${t('details.summary')}</summary>\n${body}</details>`

/** The collapsed details of a group of scopes. */
const groupDetails = (g: string, scopes: PathScopeView[]) => details(groupBody(g, scopes))

const scopesOf = (entries: [string, ScopeView][]) => entries.map(([, sc]) => sc as PathScopeView)
const pathGroups = (groups: Map<string, [string, ScopeView][]>) => PATH_GROUPS.filter(g => groups.has(g))

/**
 * The permissions of the consent screen, at most four: identity; one checkbox for every path scope ("Fully access"),
 * with the groups, paths, rels and properties in a collapsed details element; the profile's links; acting as the owner on other sites.
 */
export function permissionGroups(scopes: Map<string, ScopeView>, ownerHost: string): string {
  const groups = groupScopes(scopes), me = `<strong>${h(ownerHost)}</strong>`, paths = pathGroups(groups)
  return [
    `<label><input type="checkbox" checked disabled> <span>${t('group.identity', { me })}</span></label>`
      + (groups.has('identity') ? '\n<input type="hidden" name="scope" value="identify">' : ''),
    ...paths.length ? [`<div>
<label><input type="checkbox" name="scope" value="${h(paths.flatMap(g => groups.get(g)!.map(([str]) => str)).join(' '))}" checked> <span>${t('group.fullAccess')}</span></label>
${details(paths.map(g => `<p><strong>${groupLabel(g, scopesOf(groups.get(g)!))}</strong></p>\n${groupBody(g, scopesOf(groups.get(g)!))}`).join(''))}
</div>`] : [],
    ...groups.has('links') ? [`<div>
<label><input type="checkbox" name="scope" value="profile-links" checked> <span>${linksLabel()}</span></label>
${linksDetails()}
</div>`] : [],
    ...groups.has('actAs') ? [`<div>
<label><input type="checkbox" name="scope" value="identity-tokens" checked> <span>${actAsLabel()}</span></label>
${actAsDetails()}
</div>`] : [],
  ].join('\n')
}

/**
 * A grant's permissions on the apps page, grouped as on the consent screen. Scopes that no
 * longer parse (e.g. a well-known path that was removed from the configuration) are listed as they are.
 */
export function permissionList(scopes: [string, ScopeView | undefined][], ownerHost: string): string {
  const groups = groupScopes(scopes.filter((x): x is [string, ScopeView] => !!x[1]))
  return `<ul>
${[
    ...groups.has('identity') ? [`<li>${t('group.identity', { me: `<strong>${h(ownerHost)}</strong>` })}</li>`] : [],
    ...pathGroups(groups).map(g => `<li>${groupLabel(g, scopesOf(groups.get(g)!))}\n${groupDetails(g, scopesOf(groups.get(g)!))}</li>`),
    ...groups.has('links') ? [`<li>${linksLabel()}\n${linksDetails()}</li>`] : [],
    ...groups.has('actAs') ? [`<li>${actAsLabel()}\n${actAsDetails()}</li>`] : [],
    ...scopes.filter(([, sc]) => !sc).map(([str]) => `<li><code>${h(visible(str))}</code></li>`),
  ].join('\n')}
</ul>`
}
