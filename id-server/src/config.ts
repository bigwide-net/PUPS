import { MODERATION_ENDPOINT, MODERATION_MODEL } from 'pups-inbox'
import type { IdUser } from './user'

/** The Worker's bindings, variables and secrets (wrangler.jsonc). */
export interface Env {
  DIRECTORY: D1Database
  USERS: DurableObjectNamespace<IdUser>
  DOMAINS?: string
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
  NAME_CHECKS_PER_DAY?: string
  NAME_CHECKS_PER_DAY_TOTAL?: string
  RENAME_INTERVAL_DAYS?: string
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
  /** Names rated by the model per user and UTC day, and for all users (0: unlimited). */
  checksPerDay: number
  checksPerDayTotal: number
  renameIntervalMs: number
}

const list = (v: string | undefined) => (v ?? '').split(',').map(s => s.trim()).filter(Boolean)
const num = (v: string | undefined, dflt: number) => {
  const n = Number(v?.trim() || NaN)
  return Number.isFinite(n) && n >= 0 ? n : dflt
}

export const config = (env: Env): Config => ({
  domains: list(env.DOMAINS).map(d => d.toLowerCase().replace(/\.$/, '')),
  tokens: list(env.API_TOKENS),
  inboxSecret: env.INBOX_SECRET ?? '',
  postTtlMs: num(env.POST_TTL_HOURS, 6) * 3600_000,
  nameReleaseMs: num(env.NAME_RELEASE_DAYS, 0) * 86400_000,
  nameMin: num(env.NAME_MIN_LENGTH, 3),
  nameMax: Math.min(num(env.NAME_MAX_LENGTH, 30), 63),
  reserved: new Set(list(env.RESERVED_NAMES).map(n => n.toLowerCase())),
  maxPostChars: num(env.MAX_POST_CHARS, 10000),
  postsPerHour: num(env.POSTS_PER_HOUR, 30),
  moderation: {
    apiKey: env.NAME_MODERATION_API_KEY?.trim() || undefined,
    model: env.NAME_MODERATION_MODEL?.trim() || MODERATION_MODEL,
    endpoint: env.NAME_MODERATION_ENDPOINT?.trim() || MODERATION_ENDPOINT,
  },
  checksPerDay: num(env.NAME_CHECKS_PER_DAY, 10),
  checksPerDayTotal: num(env.NAME_CHECKS_PER_DAY_TOTAL, 2000),
  renameIntervalMs: num(env.RENAME_INTERVAL_DAYS, 28) * 86400_000,
})
