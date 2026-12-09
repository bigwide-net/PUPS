import { cloudflareTest, readD1Migrations } from '@cloudflare/vitest-plugin'
import { defineConfig } from 'vitest/config'

export default defineConfig(async () => ({
  plugins: [
    cloudflareTest({
      wrangler: { configPath: './wrangler.jsonc' },
      miniflare: {
        bindings: {
          DOMAINS: 'downread.test, ids.example',
          API_TOKENS: 'old-token, test-token',
          INBOX_SECRET: 'test-inbox-secret',
          TEST_MIGRATIONS: await readD1Migrations('./migrations'),
        },
      },
    }),
  ],
  test: { setupFiles: ['./test/apply-migrations.ts'] },
}))
