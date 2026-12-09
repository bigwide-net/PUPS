import { applyD1Migrations } from 'cloudflare:test'
import { env } from 'cloudflare:workers'

await applyD1Migrations((env as any).DIRECTORY, (env as any).TEST_MIGRATIONS)
