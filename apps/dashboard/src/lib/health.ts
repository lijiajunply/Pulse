export type HealthResult =
  | { state: 'ready'; env?: string }
  | { state: 'not-ready'; detail: string }
  | { state: 'unreachable'; detail: string }

type ReadyPayload = {
  status?: string
  env?: string
}

/**
 * 探测后端就绪状态（GET /readyz，开发环境由 Vite 代理到 Go API）。
 * 503 表示 API 可达但数据库不可用；网络错误表示后端尚未启动。
 */
export async function checkHealth(signal?: AbortSignal): Promise<HealthResult> {
  try {
    const response = await fetch('/readyz', {
      signal,
      headers: { Accept: 'application/json' },
    })

    if (response.status === 503) {
      return { state: 'not-ready', detail: 'API 已启动，但数据库连接不可用' }
    }
    if (!response.ok) {
      return { state: 'unreachable', detail: `HTTP ${response.status}` }
    }

    const payload = (await response.json().catch(() => null)) as ReadyPayload | null
    return { state: 'ready', env: payload?.env }
  } catch (error) {
    if (signal?.aborted) {
      throw error
    }
    return { state: 'unreachable', detail: '未连接到后端，可先运行 make server-dev' }
  }
}
