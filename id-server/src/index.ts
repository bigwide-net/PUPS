import type { Env } from './config'
import { route } from './routes'

/** id-server: minimal ids for Downread users (README.md). */
export { IdUser } from './user'

export default {
  fetch: (req: Request, env: Env) => route(req, env),
} satisfies ExportedHandler<Env>
