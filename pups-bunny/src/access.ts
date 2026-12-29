import { FEED_REL, restriction, setLinkAccess } from 'pups-feeds'
import { checkIdentityToken, type IdentityCache, IdentityBusy, isIdentityToken, JWKS_PATH, jwkSet, newIdentityCache } from 'pups-ui'
import { feedHost } from './feeds'
import { authenticate, bearerToken, invalidToken, requireScope } from './files'
import { modifyHostMeta, readHostMeta } from './hostmeta'
import { HttpError } from './http'
import { signingKey } from './oauth'
import { pathFromPublicUrl } from './paths'
import type { Env, Settings } from './settings'
import { assertPublicHost } from './ssrf'

/**
 * Restricted feeds (Restricted Feeds, pups-feeds' access.ts): who may read the feed file, the archives and the comment
 * feeds of a feed whose `_access` names its readers, and how host-meta.json announces it.
 */

/** The keys of other domains, per environment (one per instance in production). */
const caches = new WeakMap<Env, IdentityCache>()

/** The restricted feed that `path` belongs to, if it does. */
export const restrictedFeed = (path: string, s: Settings, env: Env) => restriction(path, s.wellKnown, feedHost(s, env).read)

/** Can the server restrict feeds? Tokens are made for the owner's origin, so the feeds' public URLs must be there. */
export const restrictsFeeds = (s: Settings) => s.wellKnown.some(e => e.rels.includes(FEED_REL) && e.url?.startsWith(s.me))

/**
 * May the request read files of a restricted feed? Decided before anything tells whether the file exists: with an
 * identity token of the owner or a listed domain, or an access token that may write the feed file.
 */
export async function authorizeReader(req: Request, feed: { feedPath: string; domains: string[] }, s: Settings, env: Env) {
  if (!/^Bearer(\s|$)/i.test(req.headers.get('authorization') ?? ''))
    throw new HttpError(401, 'identity_required', 'Only the members of this feed can read it. Subscribe with a reader that supports identity tokens.',
      { 'WWW-Authenticate': 'Bearer identity="required"' })
  const token = bearerToken(req)
  if (!token || !isIdentityToken(token)) return requireScope(await authenticate(req, s, env), feed.feedPath)
  let cache = caches.get(env)
  if (!cache) caches.set(env, cache = newIdentityCache())
  let identity
  try {
    identity = await checkIdentityToken(token, {
      audience: s.ownerOrigin, cache, fetch: (input, init) => fetch(input, init),
      checkUrl: url => assertPublicHost(new URL(url).hostname.replace(/^\[|\]$/g, ''), env, 'the URL'),
      own: async url => url == `${s.ownerOrigin}/.well-known/host-meta.json` ? JSON.stringify((await readHostMeta(s, env)).doc)
        : url == s.issuer + JWKS_PATH ? JSON.stringify(jwkSet([await signingKey(env)])) : undefined,
    })
  } catch (e) {
    if (e instanceof IdentityBusy) throw new HttpError(429, 'rate_limited', e.message, { 'Retry-After': '60' })
    throw e
  }
  if (!identity) throw invalidToken('The identity token is invalid or expired')
  if (`https://${identity.host}/` != s.me && !feed.domains.includes(identity.host))
    throw new HttpError(403, 'forbidden', `${identity.host} is not a member of this feed`)
}

/**
 * Brings the access of a feed's links in host-meta.json up to date (Restricted Feeds "In host-meta.json"), whoever
 * added them. The links don't protect the feed, so a host-meta.json that can't be changed doesn't make the write of the
 * feed fail.
 */
export async function announceAccess(feedPath: string, restricted: boolean, s: Settings, env: Env) {
  try {
    await modifyHostMeta(s, env, doc => (doc.links ?? [])
      .filter(l => l?.rel == FEED_REL && typeof l.href == 'string' && pathFromPublicUrl(l.href, s) == feedPath)
      .filter(l => setLinkAccess(l, restricted)).length > 0, false)
  } catch (e) {
    console.error('host-meta.json: setting the access of a feed failed', e)
  }
}
