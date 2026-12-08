import { afterEach, describe, expect, it, vi } from 'vitest'
import { z } from 'zod'
import {
  ApiError,
  UNAUTHORIZED_EVENT,
  apiRequest,
  toApiError,
} from './api'
import { errorResponse, jsonResponse } from '../test/harness'

const nameSchema = z.object({ name: z.string() })

function installFetch(response: Response | (() => Promise<Response>)) {
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    void input
    void init
    return typeof response === 'function' ? response() : response.clone()
  })
  vi.stubGlobal('fetch', mock)
  return mock
}

afterEach(() => {
  document.cookie = 'a2a_csrf=; Max-Age=0; path=/'
  vi.unstubAllGlobals()
})

describe('apiRequest', () => {
  it('unwraps the envelope and validates data with Zod', async () => {
    installFetch(jsonResponse({ name: 'hub' }))
    const data = await apiRequest('/api/test', { schema: nameSchema })
    expect(data).toEqual({ name: 'hub' })
  })

  it('adds X-CSRF-Token from the a2a_csrf cookie for mutations only', async () => {
    document.cookie = 'a2a_csrf=csrf-123; path=/'
    const mock = installFetch(jsonResponse({ name: 'ok' }))

    await apiRequest('/api/test', {
      method: 'POST',
      body: { hello: 'world' },
      schema: nameSchema,
    })
    const [, postInit] = mock.mock.calls[0]
    expect((postInit?.headers as Record<string, string>)['X-CSRF-Token']).toBe('csrf-123')
    expect(postInit?.method).toBe('POST')
    expect(postInit?.body).toBe(JSON.stringify({ hello: 'world' }))

    await apiRequest('/api/test', { schema: nameSchema })
    const [, getInit] = mock.mock.calls[1]
    expect((getInit?.headers as Record<string, string>)['X-CSRF-Token']).toBeUndefined()
  })

  it('maps a 401 envelope to ApiError and emits the unauthorized event', async () => {
    const listener = vi.fn()
    window.addEventListener(UNAUTHORIZED_EVENT, listener)
    installFetch(errorResponse(1002, 401, '请先登录', 'trace-401'))

    const error = await apiRequest('/api/agents').catch((value: unknown) => value)
    expect(error).toBeInstanceOf(ApiError)
    expect(error).toMatchObject({
      code: 1002,
      status: 401,
      message: '请先登录',
      traceId: 'trace-401',
    })
    expect(listener).toHaveBeenCalledTimes(1)
    window.removeEventListener(UNAUTHORIZED_EVENT, listener)
  })

  it('does not emit the unauthorized event when redirectOn401 is false', async () => {
    const listener = vi.fn()
    window.addEventListener(UNAUTHORIZED_EVENT, listener)
    installFetch(errorResponse(1002, 401, '未登录'))

    await expect(apiRequest('/api/me', { redirectOn401: false })).rejects.toMatchObject({
      status: 401,
    })
    expect(listener).not.toHaveBeenCalled()
    window.removeEventListener(UNAUTHORIZED_EVENT, listener)
  })

  it('maps non-JSON upstream failures to the contract code table', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response('bad gateway', { status: 502 })),
    )
    const error = (await apiRequest('/api/agents').catch((value: unknown) => value)) as ApiError
    expect(error.code).toBe(1006)
    expect(error.status).toBe(502)
    expect(error.message).toBe('上游服务调用失败')
  })

  it('reports unexpected response shapes as an envelope/format error', async () => {
    installFetch(jsonResponse({ name: 42 }))
    await expect(apiRequest('/api/test', { schema: nameSchema })).rejects.toMatchObject({
      code: 1008,
      message: '接口返回的数据格式与预期不符',
    })
  })

  it('propagates business error codes returned with HTTP 200', async () => {
    installFetch(jsonResponse(null, 200, { code: 1004, message: 'Agent 不存在' }))
    await expect(apiRequest('/api/agents/ag_x')).rejects.toMatchObject({
      code: 1004,
      message: 'Agent 不存在',
    })
  })

  it('maps network failures to a friendly ApiError', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => {
        throw new TypeError('Failed to fetch')
      }),
    )
    const error = (await apiRequest('/api/agents').catch((value: unknown) => value)) as ApiError
    expect(error.code).toBe(-1)
    expect(error.status).toBe(0)
    expect(error.message).toContain('无法连接到服务')
  })

  it('normalizes unknown errors with toApiError', () => {
    expect(toApiError(new Error('boom'))).toMatchObject({ code: -1, message: 'boom' })
    expect(toApiError('nope')).toMatchObject({ code: -1, message: '未知错误' })
  })
})
