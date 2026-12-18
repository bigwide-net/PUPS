import { MODERATION_ENDPOINT, MODERATION_MODEL } from 'pups-inbox'
import { IDENTITY_TOKENS_PER_MINUTE } from 'pups-ui'
import type { IdUser } from './user'

/** The Worker's bindings, variables and secrets (wrangler.jsonc). */
export interface Env {
  DIRECTORY: D1Database
  USERS: DurableObjectNamespace<IdUser>
  DOMAINS?: string
  JURISDICTION?: string
  API_TOKENS?: string
  INBOX_SECRET?: string
  POST_TTL_HOURS?: string
  NAME_RELEASE_DAYS?: string
  NAME_MIN_LENGTH?: string
  NAME_MAX_LENGTH?: string
  RESERVED_NAMES?: string
  MAX_POST_CHARS?: string
  POSTS_PER_HOUR?: string
  NAME_MODERATION_API_KEY?: string
  NAME_MODERATION_MODEL?: string
  NAME_MODERATION_ENDPOINT?: string
  CHECKS_PER_USER?: string
  NAME_CHECKS_PER_DAY_TOTAL?: string
  RENAME_INTERVAL_DAYS?: string
  IDENTITY_CLIENT_ID?: string
  IDENTITY_TOKENS_PER_MINUTE?: string
}

export interface Config {
  /** The domains of ids, lowercase; the first is the default. */
  domains: string[]
  tokens: string[]
  inboxSecret: string
  postTtlMs: number
  /** 0: the names of deleted ids are never released. */
  nameReleaseMs: number
  nameMin: number
  nameMax: number
  reserved: Set<string>
  maxPostChars: number
  /** 0: unlimited. */
  postsPerHour: number
  /** The language model that rates names (moderation.ts); off without an API key. */
  moderation: { apiKey?: string; model: string; endpoint: string }
  /** Ratings by the model per user in any 24 hours; after them, the user gets nothing checked until one is 24 hours old.
   *  And for all users per UTC day (0: unlimited). */
  checksPerUser: number
  checksPerDayTotal: number
  renameIntervalMs: number
  /** The `client_id` of the ids' identity tokens (RFC-10): the app that acts for the users, Downread. */
  identityClientId: string
  /** Identity tokens per id and minute (0: unlimited). */
  identityTokensPerMinute: number
}

const list = (v: string | undefined) => (v ?? '').split(',').map(s => s.trim()).filter(Boolean)
// The most that MAX_POST_CHARS may allow.
const MAX_POST_CHARS = 20000

const num = (v: string | undefined, dflt: number) => {
  const n = Number(v?.trim() || NaN)
  return Number.isFinite(n) && n >= 0 ? n : dflt
}

const domains = (env: Env) => list(env.DOMAINS).map(d => d.toLowerCase().replace(/\.$/, ''))

export const config = (env: Env): Config => ({
  domains: domains(env),
  tokens: list(env.API_TOKENS),
  inboxSecret: env.INBOX_SECRET ?? '',
  postTtlMs: num(env.POST_TTL_HOURS, 6) * 3600_000,
  nameReleaseMs: num(env.NAME_RELEASE_DAYS, 0) * 86400_000,
  nameMin: num(env.NAME_MIN_LENGTH, 3),
  nameMax: Math.min(num(env.NAME_MAX_LENGTH, 30), 63),
  reserved: new Set(list(env.RESERVED_NAMES).map(n => n.toLowerCase())),
  maxPostChars: Math.min(num(env.MAX_POST_CHARS, 10000), MAX_POST_CHARS),
  postsPerHour: num(env.POSTS_PER_HOUR, 30),
  moderation: {
    apiKey: env.NAME_MODERATION_API_KEY?.trim() || undefined,
    model: env.NAME_MODERATION_MODEL?.trim() || MODERATION_MODEL,
    endpoint: env.NAME_MODERATION_ENDPOINT?.trim() || MODERATION_ENDPOINT,
  },
  checksPerUser: num(env.CHECKS_PER_USER, 5),
  checksPerDayTotal: num(env.NAME_CHECKS_PER_DAY_TOTAL, 2000),
  renameIntervalMs: num(env.RENAME_INTERVAL_DAYS, 28) * 86400_000,
  identityClientId: env.IDENTITY_CLIENT_ID?.trim() || `https://${domains(env)[0]}/`,
  identityTokensPerMinute: num(env.IDENTITY_TOKENS_PER_MINUTE, IDENTITY_TOKENS_PER_MINUTE),
})

/**
 * The namespace of the ids' Durable Objects. With JURISDICTION (e.g. `eu`), they run and store their data only there.
 * A name gives another object in each jurisdiction: changing the variable later leaves the existing ids without data.
 */
export const users = (env: Env): DurableObjectNamespace<IdUser> => {
  const j = env.JURISDICTION?.trim().toLowerCase()
  return j ? env.USERS.jurisdiction(j as DurableObjectJurisdiction) : env.USERS
}

/** An id's Durable Object, by its host. */
export const userOf = (env: Env, host: string) => {
  const ns = users(env)
  return ns.get(ns.idFromName(host))
}
