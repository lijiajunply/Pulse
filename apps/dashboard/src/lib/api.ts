const API_BASE_URL = (import.meta.env.VITE_API_BASE_URL || '/api/v1').replace(/\/$/, '')

export type QueryValue = string | number | boolean | null | undefined

export type ApiRequestOptions = Omit<RequestInit, 'body'> & {
  body?: unknown
  query?: Record<string, QueryValue>
}

export class ApiError extends Error {
  readonly status: number
  readonly code?: string
  readonly requestId?: string

  constructor(message: string, init: { status: number; code?: string; requestId?: string }) {
    super(message)
    this.name = 'ApiError'
    this.status = init.status
    this.code = init.code
    this.requestId = init.requestId
  }
}

/**
 * 统一的管理 API 请求入口。路径相对于 VITE_API_BASE_URL（默认 /api/v1）。
 * 错误响应按设计约定解析 code / request_id / message。
 */
export async function apiRequest<T>(path: string, options: ApiRequestOptions = {}): Promise<T> {
  const { body, query, headers, ...init } = options
  const url = buildUrl(path, query)
  const requestHeaders = new Headers(headers)
  requestHeaders.set('Accept', 'application/json')
  const method = (init.method ?? 'GET').toUpperCase()
  if (!['GET', 'HEAD', 'OPTIONS'].includes(method) && typeof document !== 'undefined') {
    const csrf = document.cookie
      .split('; ')
      .find((item) => item.startsWith('pulse_csrf='))
      ?.split('=')[1]
    if (csrf) requestHeaders.set('X-CSRF-Token', decodeURIComponent(csrf))
  }

  let requestBody: BodyInit | undefined
  if (body !== undefined) {
    if (
      body instanceof FormData ||
      body instanceof URLSearchParams ||
      typeof body === 'string' ||
      body instanceof Blob ||
      body instanceof ArrayBuffer
    ) {
      requestBody = body
    } else {
      requestHeaders.set('Content-Type', 'application/json')
      requestBody = JSON.stringify(body)
    }
  }

  const response = await fetch(url, {
    credentials: 'include',
    ...init,
    headers: requestHeaders,
    body: requestBody,
  })

  if (!response.ok) {
    throw await toApiError(response)
  }

  if (response.status === 204) {
    return undefined as T
  }

  return (await response.json()) as T
}

function buildUrl(path: string, query?: Record<string, QueryValue>): URL {
  const normalizedPath = path.startsWith('/') ? path : `/${path}`
  const url = new URL(`${API_BASE_URL}${normalizedPath}`, window.location.origin)
  if (query) {
    for (const [key, value] of Object.entries(query)) {
      if (value !== undefined && value !== null) {
        url.searchParams.set(key, String(value))
      }
    }
  }
  return url
}

async function toApiError(response: Response): Promise<ApiError> {
  let payload: unknown = null
  try {
    payload = await response.json()
  } catch {
    payload = null
  }

  const record =
    typeof payload === 'object' && payload !== null ? (payload as Record<string, unknown>) : null
  const code =
    typeof record?.code === 'string'
      ? record.code
      : typeof record?.error === 'string'
        ? record.error
        : undefined
  const requestId =
    typeof record?.request_id === 'string'
      ? record.request_id
      : (response.headers.get('X-Request-Id') ?? undefined)
  const message =
    typeof record?.message === 'string'
      ? record.message
      : (code ?? `请求失败 (HTTP ${response.status})`)

  return new ApiError(message, { status: response.status, code, requestId })
}
