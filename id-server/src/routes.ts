import { JWKS_PATH } from 'pups-ui'
import { api } from './api'
import { config, type Env, userOf } from './config'
import { idOfHost, nameProblem } from './names'

/**
 * Requests by host: the apex of a domain serves the API at /api/v1/; `<name>.<domain>` is an id, whose requests go to
 * its Durable Object; anything else is not found.
 */
const json = (body: unknown, status: number) => Response.json(body, { status })
const notFound = () => json({ error: 'not_found', message: 'Not found' }, 404)

/** Paths of an id that other sites' scripts may use (CORS), and their methods. */
function corsMethods(path: string): string | undefined {
  if (path == '/.well-known/host-meta.json' || path == JWKS_PATH || path.startsWith('/posts/')) return 'GET, HEAD, OPTIONS'
  if (path == '/pups/mention' || path == '/pups/inbox/action') return 'POST, OPTIONS'
}

export async function route(req: Request, env: Env): Promise<Response> {
  const url = new URL(req.url)
  if (url.protocol != 'https:') {
    if (req.method == 'GET' || req.method == 'HEAD') return Response.redirect(`https://${url.host}${url.pathname}${url.search}`, 301)
    return json({ error: 'https_required', message: 'Use HTTPS' }, 403)
  }
  const c = config(env)
  const host = url.hostname.toLowerCase()
  if (c.domains.includes(host)) return url.pathname.startsWith('/api/') ? api(req, url, env, c) : notFound()
  const id = idOfHost(host, c)
  if (!id || nameProblem(id.name, c)) return notFound()
  const methods = corsMethods(url.pathname)
  if (methods && req.method == 'OPTIONS')
    return new Response(null, {
      status: 204, headers: {
        'access-control-allow-origin': '*', 'access-control-allow-methods': methods, 'access-control-allow-headers': 'Authorization, Content-Type',
        'access-control-max-age': '86400',
      },
    })
  const res = await userOf(env, host).fetch(req)
  if (!methods) return res
  const out = new Response(res.body, res)
  out.headers.set('access-control-allow-origin', '*')
  return out
}
