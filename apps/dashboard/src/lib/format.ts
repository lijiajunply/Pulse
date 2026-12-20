export function formatNumber(value: number | null | undefined): string {
  if (value === null || value === undefined) return '—'
  return new Intl.NumberFormat('zh-CN').format(value)
}

export function formatPercent(value: number | null | undefined, digits = 1): string {
  if (value === null || value === undefined || Number.isNaN(value)) return '—'
  return `${(value * 100).toFixed(digits)}%`
}

export function formatDateTime(value: string | null | undefined): string {
  if (!value) return '—'
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return value
  return new Intl.DateTimeFormat('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  }).format(d)
}

export function formatDuration(ms: number | null | undefined): string {
  if (ms === null || ms === undefined) return '未知'
  if (ms < 1000) return `${Math.round(ms)} ms`
  return `${(ms / 1000).toFixed(2)} s`
}

export function isoDaysAgo(days: number): { from: string; to: string } {
  const to = new Date()
  const from = new Date(to.getTime() - days * 24 * 60 * 60 * 1000)
  return { from: from.toISOString(), to: to.toISOString() }
}

export function friendlyError(error: unknown): string {
  if (error && typeof error === 'object') {
    const e = error as { message?: string; code?: string; status?: number; requestId?: string }
    const parts = [e.message || '请求失败']
    if (e.code) parts.push(`错误码 ${e.code}`)
    if (e.requestId) parts.push(`请求 ${e.requestId}`)
    return parts.join(' · ')
  }
  return String(error)
}
