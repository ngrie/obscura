export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    /** Seconds from the Retry-After header, if any. */
    readonly retryAfter?: number,
  ) {
    super(message)
    this.name = 'ApiError'
  }
}

type UnauthorizedHandler = () => void
let unauthorizedHandler: UnauthorizedHandler | null = null

/**
 * Called whenever a protected endpoint answers 401 "unauthorized", i.e. the
 * session is gone. Login's 401 "wrong_password" does not count.
 */
export function onUnauthorized(handler: UnauthorizedHandler | null) {
  unauthorizedHandler = handler
}

export function notifyUnauthorized() {
  unauthorizedHandler?.()
}

export function parseRetryAfter(value: string | null): number | undefined {
  if (!value) return undefined
  const seconds = Number(value)
  return Number.isFinite(seconds) && seconds >= 0 ? seconds : undefined
}

export function toApiError(status: number, body: unknown, retryAfter?: number): ApiError {
  let code = `http_${status}`
  let message = `HTTP ${status}`
  if (body && typeof body === 'object') {
    const b = body as Record<string, unknown>
    if (typeof b.error === 'string') code = b.error
    if (typeof b.message === 'string') message = b.message
  }
  const err = new ApiError(status, code, message, retryAfter)
  if (status === 401 && code === 'unauthorized') notifyUnauthorized()
  return err
}

export async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const init: RequestInit = {
    method,
    credentials: 'same-origin',
    cache: 'no-store',
    headers: { Accept: 'application/json' },
  }
  if (body !== undefined) {
    init.headers = { ...init.headers, 'Content-Type': 'application/json' }
    init.body = JSON.stringify(body)
  }
  const res = await send(path, init)
  if (res.status === 204) return undefined as T
  return (await res.json().catch(() => null)) as T
}

export async function requestText(path: string): Promise<string> {
  const res = await send(path, { credentials: 'same-origin', cache: 'no-store' })
  try {
    return await res.text()
  } catch {
    throw new ApiError(0, 'network', 'network error')
  }
}

async function send(path: string, init: RequestInit): Promise<Response> {
  let res: Response
  try {
    res = await fetch(path, init)
  } catch {
    throw new ApiError(0, 'network', 'network error')
  }
  if (!res.ok) {
    const data: unknown = await res.json().catch(() => null)
    throw toApiError(res.status, data, parseRetryAfter(res.headers.get('Retry-After')))
  }
  return res
}
