import { useEffect, useState } from 'react'
import { Pause, Play, RefreshCw } from 'lucide-react'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest } from '@/lib/api'
import { formatDateTime, formatDuration, friendlyError } from '@/lib/format'
import type { LiveEvent } from '@/lib/types'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { EmptyState, PageHeader } from '@/components/page'

interface LiveResponse {
  data: LiveEvent[]
  as_of: string
  timezone: string
  sample_size: number
  warnings: string[]
  next_cursor?: string
}

export function LivePage() {
  const { project, env, app } = useProjectContext()
  const [paused, setPaused] = useState(false)
  const [eventFilter, setEventFilter] = useState('')
  const [events, setEvents] = useState<LiveEvent[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [selected, setSelected] = useState<LiveEvent | null>(null)
  const [lastUpdated, setLastUpdated] = useState<string | null>(null)
  const [reloadKey, setReloadKey] = useState(0)

  useEffect(() => {
    let cancelled = false
    let cursor: string | undefined
    const seen = new Set<string>()
    setEvents([])
    setSelected(null)
    setError(null)
    setLoading(true)

    const load = async (initial: boolean) => {
      try {
        const response = await apiRequest<LiveResponse>(`/projects/${project.id}/events/live`, {
          query: {
            environment_id: env.id,
            ...(app ? { application_id: app.id } : {}),
            ...(eventFilter.trim() ? { event: eventFilter.trim() } : {}),
            ...(cursor ? { cursor } : {}),
            limit: 100,
          },
        })
        if (cancelled) return
        const fresh = response.data.filter((item) => {
          const key = `${item.event_id}|${item.received_at}`
          if (seen.has(key)) return false
          seen.add(key)
          return true
        })
        if (fresh.length > 0) {
          setEvents((prev) => [...fresh, ...prev].slice(0, 500))
        }
        if (response.next_cursor) cursor = response.next_cursor
        setLastUpdated(response.as_of)
        setError(null)
      } catch (err) {
        if (!cancelled) setError(friendlyError(err))
      } finally {
        if (!cancelled && initial) setLoading(false)
      }
    }

    void load(true)
    if (!paused) {
      const timer = window.setInterval(() => void load(false), 5000)
      return () => {
        cancelled = true
        window.clearInterval(timer)
      }
    }
    return () => {
      cancelled = true
    }
  }, [project.id, env.id, app, eventFilter, paused, reloadKey])

  return (
    <div className="space-y-5">
      <PageHeader
        title="实时事件"
        description="默认近 15 分钟、最长 24 小时；每 5 秒游标轮询，支持暂停、筛选与脱敏明细。列表不展示匿名 ID 与原始上下文。"
        actions={
          <>
            <Button variant="outline" size="sm" onClick={() => setPaused((value) => !value)}>
              {paused ? <Play aria-hidden="true" /> : <Pause aria-hidden="true" />}
              {paused ? '继续轮询' : '暂停'}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                setPaused(false)
                setReloadKey((key) => key + 1)
              }}
            >
              <RefreshCw aria-hidden="true" />
              刷新
            </Button>
          </>
        }
      />

      <div className="flex flex-wrap items-center gap-2">
        <Input
          aria-label="按事件名筛选"
          placeholder="按事件名筛选（如 schedule_ready）"
          value={eventFilter}
          onChange={(event) => setEventFilter(event.target.value)}
          className="max-w-xs"
        />
        <Badge variant="outline">环境 {env.name}</Badge>
        <Badge variant="outline">项目时区 {project.timezone}</Badge>
        {lastUpdated && <Badge variant="outline">轮询时间 {formatDateTime(lastUpdated)}</Badge>}
        <Badge variant={paused ? 'secondary' : 'default'}>
          {paused ? '已暂停' : '轮询中（5s）'}
        </Badge>
      </div>

      {error && (
        <Alert variant="destructive">
          <AlertTitle>实时事件读取失败</AlertTitle>
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      )}

      <Card>
        <CardHeader>
          <CardTitle>最近事件（{events.length}）</CardTitle>
          <CardDescription>
            实时明细需要项目管理员，或开发角色在非生产环境中查看；生产环境对开发角色隐藏明文明细。
          </CardDescription>
        </CardHeader>
        <CardContent>
          {loading ? (
            <p className="text-sm text-muted-foreground">加载中…</p>
          ) : events.length === 0 ? (
            <EmptyState
              title="最近 15 分钟没有事件"
              description="确认客户端使用正确环境 Key 并已同意采集；事件时间需在协议窗口内。"
            />
          ) : (
            <div className="overflow-x-auto rounded-lg border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>接收时间</TableHead>
                    <TableHead>事件</TableHead>
                    <TableHead>来源</TableHead>
                    <TableHead>版本</TableHead>
                    <TableHead>平台</TableHead>
                    <TableHead>结果</TableHead>
                    <TableHead className="text-right">耗时</TableHead>
                    <TableHead className="text-right">延迟</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {events.map((item) => (
                    <TableRow
                      key={`${item.event_id}-${item.received_at}`}
                      className="cursor-pointer"
                      onClick={() => setSelected(item)}
                    >
                      <TableCell className="tabular-nums">
                        {formatDateTime(item.received_at)}
                      </TableCell>
                      <TableCell className="font-mono text-xs">{item.event}</TableCell>
                      <TableCell>
                        <Badge variant="outline">{item.source}</Badge>
                      </TableCell>
                      <TableCell>{item.app_version ?? '—'}</TableCell>
                      <TableCell>{item.platform ?? '—'}</TableCell>
                      <TableCell>{item.result ?? '—'}</TableCell>
                      <TableCell className="text-right tabular-nums">
                        {formatDuration(item.duration_ms)}
                      </TableCell>
                      <TableCell className="text-right tabular-nums">
                        {item.latency_ms} ms
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>

      <Sheet open={selected !== null} onOpenChange={(open) => !open && setSelected(null)}>
        <SheetContent side="right" className="overflow-y-auto">
          <SheetHeader>
            <SheetTitle>{selected?.event}</SheetTitle>
            <SheetDescription>脱敏事件明细（仅受控字段与已声明属性）</SheetDescription>
          </SheetHeader>
          {selected && (
            <div className="space-y-3 px-4 pb-4 text-xs">
              <dl className="space-y-1">
                <div className="flex justify-between gap-2">
                  <dt className="text-muted-foreground">事件 ID</dt>
                  <dd className="font-mono">{selected.event_id}</dd>
                </div>
                <div className="flex justify-between gap-2">
                  <dt className="text-muted-foreground">版本 / 类型</dt>
                  <dd>
                    v{selected.version} · {selected.type}
                  </dd>
                </div>
                <div className="flex justify-between gap-2">
                  <dt className="text-muted-foreground">发生时间</dt>
                  <dd>{formatDateTime(selected.occurred_at)}</dd>
                </div>
                <div className="flex justify-between gap-2">
                  <dt className="text-muted-foreground">接收时间</dt>
                  <dd>{formatDateTime(selected.received_at)}</dd>
                </div>
                <div className="flex justify-between gap-2">
                  <dt className="text-muted-foreground">来源 / 平台</dt>
                  <dd>
                    {selected.source} · {selected.platform ?? '—'}
                  </dd>
                </div>
                <div className="flex justify-between gap-2">
                  <dt className="text-muted-foreground">版本 / 结果</dt>
                  <dd>
                    {selected.app_version ?? '—'} · {selected.result ?? '—'}
                  </dd>
                </div>
              </dl>
              <pre className="overflow-x-auto rounded-lg bg-muted p-3 font-mono text-[11px] leading-5">
                {JSON.stringify(selected.properties, null, 2)}
              </pre>
            </div>
          )}
        </SheetContent>
      </Sheet>
    </div>
  )
}
