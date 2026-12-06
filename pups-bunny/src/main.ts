import * as BunnySDK from '@bunny.net/edgescript-sdk'
import { handle } from './index'
import { ENV_KEYS, envFrom } from './settings'

/** The Edge Script: a standalone script, the origin of its pull zone. */
declare const Deno: { env: { get(key: string): string | undefined, toObject(): Record<string, string> } } | undefined
/** All variables and secrets, so that a storage zone connected in the dashboard is found under Bunny's names; else only ours. */
function vars(): Record<string, string | undefined> {
  if (typeof Deno == 'undefined') return (globalThis as any).process?.env ?? {}
  try {
    return Deno.env.toObject()
  } catch {
    return Object.fromEntries(ENV_KEYS.map(k => [k, Deno!.env.get(k)]))
  }
}
const env = envFrom(vars())

// Work after the response, such as checking webmentions (https://docs.bunny.net/docs/scripting/runtime).
declare const Bunny: { v1?: { waitUntil?(work: Promise<unknown>): void } } | undefined
const waitUntil = typeof Bunny != 'undefined' ? Bunny.v1?.waitUntil : undefined
if (waitUntil) env.waitUntil = work => waitUntil(work)

BunnySDK.net.http.serve(req => handle(req, env))
