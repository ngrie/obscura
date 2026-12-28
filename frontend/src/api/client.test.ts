import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError, onUnauthorized, request, toApiError } from './client'
import { errorText } from './errors'

describe('api client', () => {
  afterEach(() => {
    onUnauthorized(null)
    vi.unstubAllGlobals()
  })

  it('notifies only for an ended session, not for a wrong password', () => {
    const handler = vi.fn()
    onUnauthorized(handler)
    toApiError(401, { error: 'wrong_password', message: 'x' })
    expect(handler).not.toHaveBeenCalled()
    toApiError(401, { error: 'unauthorized', message: 'x' })
    expect(handler).toHaveBeenCalledOnce()
  })

  it('parses JSON errors including Retry-After', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ error: 'rate_limited', message: 'slow down' }), {
          status: 429,
          headers: { 'Retry-After': '12' },
        }),
      ),
    )
    const err = await request('POST', '/api/login', { password: 'x' }).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 429, code: 'rate_limited', retryAfter: 12 })
    expect(errorText(err)).toBe('Zu viele Versuche. Bitte in 12 s erneut versuchen.')
  })

  it('sends JSON bodies and returns undefined for 204', async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 204 }))
    vi.stubGlobal('fetch', fetchMock)
    await expect(request('POST', '/api/lock', { a: 1 })).resolves.toBeUndefined()
    const init = fetchMock.mock.calls[0]?.[1] as RequestInit
    expect(init.body).toBe('{"a":1}')
    expect((init.headers as Record<string, string>)['Content-Type']).toBe('application/json')
  })

  it('maps network failures', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('offline')))
    const err = await request('GET', '/api/status').catch((e: unknown) => e)
    expect(err).toMatchObject({ status: 0, code: 'network' })
  })
})
