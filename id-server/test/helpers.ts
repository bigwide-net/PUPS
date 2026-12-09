import { runDurableObjectAlarm, runInDurableObject } from 'cloudflare:test'
import { env } from 'cloudflare:workers'
import { vi } from 'vitest'
import worker from '../src/index'

export const API = 'https://downread.test/api/v1'
export const TOKEN = 'test-token'

let envOverride: object | undefined
/** Runs every following call() with these variables added; without, with the configured environment. */
export const useVars = (vars?: Record<string, string>) => envOverride = vars && { ...env, ...vars }

export const call = (url: string, init?: RequestInit): Promise<Response> =>
  worker.fetch(new Request(url, init), (envOverride ?? env) as any)

/** A request to the API with the token, JSON in and out. */
export async function api(method: string, path: string, body?: unknown, token = TOKEN): Promise<{ status: number; body: any; res: Response }> {
  const res = await call(API + path, {
    method, headers: { authorization: `Bearer ${token}`, ...body != undefined && { 'content-type': 'application/json' } },
    ...body != undefined && { body: JSON.stringify(body) },
  })
  const text = await res.text()
  return { status: res.status, body: text ? JSON.parse(text) : undefined, res }
}

export const register = (userId: string, name: string, displayName = 'Tim', extra: Record<string, unknown> = {}) =>
  api('POST', '/users', { userId, name, displayName, ...extra })

/** Other sites on the fake network: a document, or a function that answers requests (and records them). */
export type Site = { status?: number; headers?: Record<string, string>; body: string } | ((req: Request) => Response | Promise<Response>)
export const web = new Map<string, Site>()
/** The POST requests to the fake network: URL and form fields. */
export const posted: { url: string; form: Record<string, string> }[] = []

export function mockFetch() {
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const req = new Request(input as any, init)
    if (req.method == 'POST') posted.push({ url: req.url, form: Object.fromEntries(new URLSearchParams(await req.clone().text())) })
    const site = web.get(req.url)
    if (typeof site == 'function') return site(req)
    return site ? new Response(site.body, { status: site.status ?? 200, headers: site.headers }) : new Response('not found', { status: 404 })
  })
}

export const jsonFeed = (items: unknown[], extra: Record<string, unknown> = {}) =>
  JSON.stringify({ version: 'https://jsonfeed.org/version/1.1', title: 'A feed', ...extra, items })

/** host-meta.json with a mention endpoint for a host, and the endpoint answering 202. */
export function mentionable(host: string, status = 202) {
  web.set(`https://${host}/.well-known/host-meta.json`, {
    headers: { 'content-type': 'application/json' }, body: JSON.stringify({ links: [{ rel: 'https://bigwide.net/ns/mention', href: `https://${host}/mention` }] }),
  })
  web.set(`https://${host}/mention`, () => Response.json({ message: 'Accepted' }, { status }))
}

export const user = (host: string) => (env as any).USERS.get((env as any).USERS.idFromName(host))

/** Runs a query in the storage of an id. */
export const sql = (host: string, query: string, ...bindings: unknown[]): Promise<Record<string, any>[]> =>
  (runInDurableObject as any)(user(host), (_o: unknown, state: DurableObjectState) => state.storage.sql.exec(query, ...bindings).toArray())

/** The jobs that are due; none if the id's storage was deleted. */
const dueJobs = async (host: string) => (await sql(host, "SELECT name FROM sqlite_master WHERE name = 'queue'")).length
  ? (await sql(host, 'SELECT job FROM queue')).filter(r => (JSON.parse(r.job).due ?? 0) <= Date.now()).length : 0

/**
 * Runs the alarm of an id (post expiry, the queue), until no job is due. An alarm set for now may also fire by itself,
 * so this waits for the queue rather than for the run.
 */
export async function runAlarm(host: string) {
  for (let i = 0; i < 100; i++) {
    await runDurableObjectAlarm(user(host))
    if (!await dueJobs(host)) return
    await scheduler.wait(10)
  }
  throw new Error(`The queue of ${host} doesn't get empty`)
}
