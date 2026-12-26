import './zod-config'
import { z, ZodError } from 'zod'
import { getCsrfToken } from './csrf'

/** Shape of the JSON envelope used by every API endpoint. */
const envelopeSchema = z.object({
  code: z.number().int(),
  data: z.unknown(),
  message: z.string().nullish(),
  trace_id: z.string().nullish(),
})

export type ApiEnvelope = z.infer<typeof envelopeSchema>

export type QueryParams = Record<string, string | number | boolean | null | undefined>

const SAFE_METHODS = new Set(['GET', 'HEAD', 'OPTIONS'])

const FALLBACK_BY_STATUS: Record<number, string> = {
  400: '请求参数有误',
  401: '登录状态已失效，请重新登录',
  403: '没有访问权限',
  404: '请求的资源不存在',
  409: '操作与当前状态冲突',
  429: '请求过于频繁，请稍后再试',
  500: '服务内部错误',
  502: '上游服务调用失败',
  503: '服务暂不可用',
  504: '上游服务响应超时',
}

const CODE_BY_STATUS: Record<number, number> = {
  400: 1001,
  401: 1002,
  403: 1003,
  404: 1004,
  409: 1005,
  429: 1007,
  500: 1008,
  502: 1006,
  503: 1008,
  504: 1006,
}

export const UNAUTHORIZED_EVENT = 'a2a:unauthorized'

export class ApiError extends Error {
  readonly code: number
  readonly status: number
  readonly traceId: string
  readonly details: unknown

  constructor(input: {
    code: number
    status: number
    message: string
    traceId?: string
    details?: unknown
  }) {
    super(input.message)
    this.name = 'ApiError'
    this.code = input.code
    this.status = input.status
    this.traceId = input.traceId ?? ''
    this.details = input.details
  }

  get isUnauthorized(): boolean {
    return this.status === 401 || this.code === 1002
  }

  get isNotFound(): boolean {
    return this.status === 404 || this.code === 1004
  }

  get isForbidden(): boolean {
    return this.status === 403 || this.code === 1003
  }
}

export interface ApiRequestOptions<T> {
  method?: 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE'
  body?: unknown
  schema?: z.ZodType<T>
  query?: QueryParams
  signal?: AbortSignal
  headers?: Record<string, string>
  /** Set to false for `/api/me` and the login page to avoid redirect loops. */
  redirectOn401?: boolean
}

export function buildQueryString(params: QueryParams | undefined): string {
  if (!params) return ''
  const search = new URLSearchParams()
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === '') continue
    search.set(key, String(value))
  }
  const text = search.toString()
  return text ? `?${text}` : ''
}

function buildURL(path: string, query: QueryParams | undefined): string {
  const suffix = buildQueryString(query)
  if (!suffix) return path
  return path.includes('?') ? `${path}&${suffix.slice(1)}` : `${path}${suffix}`
}

function emitUnauthorized(): void {
  if (typeof window === 'undefined') return
  window.dispatchEvent(new CustomEvent(UNAUTHORIZED_EVENT))
}

function fallbackMessage(status: number): string {
  return FALLBACK_BY_STATUS[status] ?? `请求失败（HTTP ${status}）`
}

function errorCodeForStatus(status: number): number {
  return CODE_BY_STATUS[status] ?? 1008
}

function isAbortError(error: unknown): boolean {
  return (
    (error instanceof DOMException && error.name === 'AbortError') ||
    (error instanceof Error && error.name === 'AbortError')
  )
}

async function readJSON(response: Response): Promise<unknown> {
  const text = await response.text()
  if (!text.trim()) return undefined
  try {
    return JSON.parse(text) as unknown
  } catch {
    return undefined
  }
}

function parseEnvelope(payload: unknown): ApiEnvelope | null {
  const parsed = envelopeSchema.safeParse(payload)
  return parsed.success ? parsed.data : null
}

function errorFromEnvelope(
  response: Response,
  envelope: ApiEnvelope | null,
  fallback: string,
): ApiError {
  return new ApiError({
    code: envelope?.code ?? errorCodeForStatus(response.status),
    status: response.status,
    message: envelope?.message?.trim() || fallback,
    traceId: envelope?.trace_id ?? '',
  })
}

export async function apiRequest<T = null>(
  path: string,
  options: ApiRequestOptions<T> = {},
): Promise<T> {
  const method = options.method ?? 'GET'
  const headers: Record<string, string> = {
    Accept: 'application/json',
    ...options.headers,
  }
  if (options.body !== undefined) headers['Content-Type'] = 'application/json'
  if (!SAFE_METHODS.has(method)) {
    const csrf = getCsrfToken()
    if (csrf) headers['X-CSRF-Token'] = csrf
  }

  let response: Response
  try {
    response = await fetch(buildURL(path, options.query), {
      method,
      headers,
      credentials: 'same-origin',
      signal: options.signal,
      body: options.body === undefined ? undefined : JSON.stringify(options.body),
    })
  } catch (error) {
    if (isAbortError(error)) throw error
    throw new ApiError({
      code: -1,
      status: 0,
      message: '无法连接到服务，请检查网络后重试',
      details: error,
    })
  }

  if (response.status === 204) return null as T

  const payload = await readJSON(response)
  const envelope = parseEnvelope(payload)

  if (!response.ok || (envelope && envelope.code !== 0)) {
    if (response.status === 401 && options.redirectOn401 !== false) emitUnauthorized()
    throw errorFromEnvelope(
      response,
      envelope,
      response.ok ? '服务返回了异常的业务状态' : fallbackMessage(response.status),
    )
  }

  if (!envelope) {
    throw new ApiError({
      code: 1008,
      status: response.status,
      message: '服务返回的数据无法解析',
    })
  }

  if (!options.schema) return envelope.data as T

  const parsed = options.schema.safeParse(envelope.data)
  if (!parsed.success) {
    throw new ApiError({
      code: 1008,
      status: response.status,
      message: '接口返回的数据格式与预期不符',
      traceId: envelope.trace_id ?? '',
      details: parsed.error.issues,
    })
  }
  return parsed.data
}

/**
 * Starts a server-sent event request (POST with a JSON body, or GET to attach
 * to an existing stream) using fetch streaming. The caller owns the response
 * body reader and the abort signal.
 */
export async function openEventStream(
  path: string,
  body?: unknown,
  options: { signal?: AbortSignal; redirectOn401?: boolean; method?: 'GET' | 'POST' } = {},
): Promise<Response> {
  const method = options.method ?? 'POST'
  const headers: Record<string, string> = {
    Accept: 'text/event-stream',
    'Cache-Control': 'no-cache',
  }
  if (method === 'POST') {
    headers['Content-Type'] = 'application/json'
    const csrf = getCsrfToken()
    if (csrf) headers['X-CSRF-Token'] = csrf
  }

  let response: Response
  try {
    response = await fetch(path, {
      method,
      headers,
      credentials: 'same-origin',
      body: method === 'POST' ? JSON.stringify(body) : undefined,
      signal: options.signal,
    })
  } catch (error) {
    if (isAbortError(error)) throw error
    throw new ApiError({
      code: -1,
      status: 0,
      message: '无法连接到服务，请检查网络后重试',
      details: error,
    })
  }

  if (!response.ok) {
    const payload = await readJSON(response).catch(() => undefined)
    const envelope = parseEnvelope(payload)
    if (response.status === 401 && options.redirectOn401 !== false) emitUnauthorized()
    throw errorFromEnvelope(response, envelope, fallbackMessage(response.status))
  }

  const contentType = response.headers.get('content-type') ?? ''
  if (!contentType.includes('text/event-stream')) {
    throw new ApiError({
      code: 1008,
      status: response.status,
      message: '服务没有返回事件流，可能是一次性回复或接口异常',
    })
  }

  return response
}

export function toApiError(error: unknown): ApiError {
  if (error instanceof ApiError) return error
  if (isAbortError(error)) {
    return new ApiError({ code: 0, status: 0, message: '请求已取消' })
  }
  if (error instanceof ZodError) {
    return new ApiError({ code: 1008, status: 0, message: '数据校验失败', details: error.issues })
  }
  if (error instanceof Error) {
    return new ApiError({ code: -1, status: 0, message: error.message || '未知错误' })
  }
  return new ApiError({ code: -1, status: 0, message: '未知错误' })
}

export function describeApiError(error: unknown, fallback = '操作失败，请稍后重试'): string {
  const apiError = toApiError(error)
  if (apiError.code === -1 && apiError.status === 0) {
    return apiError.message || fallback
  }
  return apiError.message || fallback
}

export { isAbortError }
