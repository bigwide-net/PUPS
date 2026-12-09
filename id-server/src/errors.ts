/** An error of the API; becomes `{"error", "message", ...extra}` with the status and headers. */
export class ApiError extends Error {
  constructor(public status: number, public code: string, message: string, public extra: Record<string, unknown> = {},
    public headers: Record<string, string> = {}) {
    super(message)
  }
}
