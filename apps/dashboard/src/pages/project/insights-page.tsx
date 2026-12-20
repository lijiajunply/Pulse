import { useMemo, useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import type { EChartsOption } from 'echarts'
import { Download, Play, Save, Trash2 } from 'lucide-react'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest } from '@/lib/api'
import { formatDateTime, formatNumber, friendlyError, isoDaysAgo } from '@/lib/format'
import type {
  DataResponse,
  EventDefinition,
  ListResponse,
  SavedInsight,
  TrendResponse,
} from '@/lib/types'
import { EChart } from '@/components/e-chart'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { ErrorPanel, LoadingBlock, PageHeader, WarningBadges } from '@/components/page'

const AGGREGATIONS = [
  { value: 'event_count', label: '事件次数' },
  { value: 'unique_installations', label: '去重实例' },
  { value: 'unique_users', label: '去重用户（关联优先）' },
  { value: 'identified_users', label: '已识别主体' },
  { value: 'success_rate', label: '业务成功率' },
  { value: 'p50_duration_ms', label: 'P50 耗时（毫秒）' },
  { value: 'p95_duration_ms', label: 'P95 耗时（毫秒）' },
  { value: 'avg_duration_ms', label: '平均耗时（毫秒）' },
]

const BREAKDOWNS = [
  { value: 'all', label: '不分组' },
  { value: 'platform', label: '平台' },
  { value: 'app_version', label: '版本' },
  { value: 'source', label: '来源' },
  { value: 'result', label: '结果' },
]

interface TrendQuery {
  environment_id: string
  application_id?: string
  from: string
  to: string
  event: string
  aggregation: string
  interval: string
  breakdown: string[]
  filters: unknown[]
}

export function InsightsPage() {
  const { project, env, app } = useProjectContext()
  const queryClient = useQueryClient()
  const definitionsQuery = useQuery({
    queryKey: ['project', project.id, 'definitions'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<EventDefinition>>(`/projects/${project.id}/definitions`, { signal }),
  })
  const savedQuery = useQuery({
    queryKey: ['project', project.id, 'insights'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<SavedInsight>>(`/projects/${project.id}/insights`, { signal }),
  })
  const eventNames = useMemo(() => {
    const map = new Map<string, EventDefinition>()
    for (const def of definitionsQuery.data?.data ?? []) {
      const prev = map.get(def.event_name)
      if (!prev || def.event_version > prev.event_version) map.set(def.event_name, def)
    }
    return [...map.values()].sort((a, b) => a.event_name.localeCompare(b.event_name))
  }, [definitionsQuery.data])

  const [eventName, setEventName] = useState('')
  const [aggregation, setAggregation] = useState('event_count')
  const [interval, setInterval] = useState<'hour' | 'day' | 'week' | 'month'>('day')
  const [breakdown, setBreakdown] = useState('all')
  const [days, setDays] = useState(7)
  const [filtersText, setFiltersText] = useState('[]')
  const [saveName, setSaveName] = useState('')
  const [formError, setFormError] = useState<string | null>(null)
  const [exportToken, setExportToken] = useState<string | null>(null)
  const [exportMessage, setExportMessage] = useState<string | null>(null)

  const selectedEvent = eventName || eventNames[0]?.event_name || ''

  const buildQuery = (): TrendQuery => {
    const window = isoDaysAgo(days)
    const parsedFilters = JSON.parse(filtersText || '[]') as unknown
    if (!Array.isArray(parsedFilters)) throw new Error('filters 必须是 JSON 数组')
    return {
      environment_id: env.id,
      ...(app ? { application_id: app.id } : {}),
      from: window.from,
      to: window.to,
      event: selectedEvent,
      aggregation,
      interval,
      breakdown: breakdown && breakdown !== 'all' ? [breakdown] : [],
      filters: parsedFilters,
    }
  }

  const runQuery = useMutation({
    mutationFn: (query: TrendQuery) =>
      apiRequest<TrendResponse>(`/projects/${project.id}/insights/trends`, {
        method: 'POST',
        body: query,
      }),
    onSuccess: () => setFormError(null),
  })

  const saveInsight = useMutation({
    mutationFn: async ({ name, query }: { name: string; query: TrendQuery }) =>
      apiRequest<DataResponse<SavedInsight>>(`/projects/${project.id}/insights`, {
        method: 'POST',
        body: { name, kind: breakdown && breakdown !== 'all' ? 'breakdown' : 'trend', query },
      }),
    onSuccess: async () => {
      setSaveName('')
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'insights'] })
    },
  })

  const deleteInsight = useMutation({
    mutationFn: (id: string) =>
      apiRequest<void>(`/projects/${project.id}/insights/${id}`, { method: 'DELETE' }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'insights'] })
    },
  })

  const duplicateInsight = useMutation({
    mutationFn: (id: string) =>
      apiRequest<DataResponse<SavedInsight>>(`/projects/${project.id}/insights/${id}/duplicate`, {
        method: 'POST',
      }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'insights'] })
    },
  })

  const requestExport = useMutation({
    mutationFn: (query: TrendQuery) =>
      apiRequest<{
        data: { id: string; download_token: string; status: string; expires_at: string }
      }>(`/projects/${project.id}/exports`, { method: 'POST', body: { kind: 'trends', query } }),
    onSuccess: (res) => {
      setExportToken(res.data.download_token)
      setExportMessage(`导出任务 ${res.data.id} 已创建（${res.data.status}），凭证仅展示一次`)
      void queryClient.invalidateQueries({ queryKey: ['project', project.id, 'exports'] })
    },
  })

  const submitRun = (submitEvent: FormEvent) => {
    submitEvent.preventDefault()
    try {
      const query = buildQuery()
      if (!query.event) {
        setFormError('请选择事件')
        return
      }
      setFormError(null)
      runQuery.mutate(query)
    } catch (error) {
      setFormError(friendlyError(error))
    }
  }

  const loadSaved = (insight: SavedInsight) => {
    const q = insight.query as Partial<TrendQuery>
    if (q.event) setEventName(q.event)
    if (q.aggregation) setAggregation(q.aggregation)
    if (q.interval) setInterval(q.interval as typeof interval)
    if (Array.isArray(q.breakdown)) setBreakdown(q.breakdown[0] ?? 'all')
    if (Array.isArray(q.filters)) setFiltersText(JSON.stringify(q.filters, null, 2))
    runQuery.mutate({ ...buildQuery(), ...q, environment_id: env.id, application_id: app?.id })
  }

  const data = runQuery.data
  const chartOption = useMemo<EChartsOption>(() => {
    const seriesData = data?.data.series ?? []
    const buckets = [...new Set(seriesData.flatMap((s) => s.points.map((p) => p.bucket)))].sort()
    return {
      animation: false,
      legend: { top: 0, textStyle: { fontSize: 10 } },
      grid: { left: 48, right: 16, top: 32, bottom: 32 },
      tooltip: { trigger: 'axis' },
      xAxis: { type: 'category', data: buckets, axisLabel: { fontSize: 10 } },
      yAxis: { type: 'value', axisLabel: { fontSize: 10 } },
      series: seriesData.map((s, index) => {
        const byKey = new Map(s.points.map((p) => [p.bucket, p.value]))
        const name =
          Object.entries(s.dimensions)
            .map(([k, v]) => `${k}=${v}`)
            .join(', ') || '全部'
        return {
          name,
          type: 'line',
          symbolSize: 4,
          data: buckets.map((bucket) => byKey.get(bucket) ?? 0),
          lineStyle: { width: 2 },
          color: ['#52525b', '#71717a', '#a1a1aa', '#3f3f46'][index % 4],
        }
      }),
    }
  }, [data])

  const saved = savedQuery.data?.data ?? []

  return (
    <div className="space-y-5">
      <PageHeader
        title="自定义分析"
        description="结构化趋势与分组查询：事件、属性过滤、聚合与分组均由固定 SQL 表达式编译并绑定参数；最多 10 个过滤、2 个分组，结果附时区、样本量与数据水位。"
      />

      <Card>
        <CardHeader>
          <CardTitle>趋势查询</CardTitle>
          <CardDescription>聚合口径与概览一致；P50/P95 使用精确离散分位。</CardDescription>
        </CardHeader>
        <CardContent>
          <form className="space-y-3" onSubmit={submitRun}>
            <div className="grid gap-2 md:grid-cols-4">
              <Select value={selectedEvent} onValueChange={setEventName}>
                <SelectTrigger aria-label="选择事件">
                  <SelectValue placeholder="选择事件" />
                </SelectTrigger>
                <SelectContent>
                  {eventNames.map((def) => (
                    <SelectItem key={def.event_name} value={def.event_name}>
                      {def.event_name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Select value={aggregation} onValueChange={setAggregation}>
                <SelectTrigger aria-label="聚合方式">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {AGGREGATIONS.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Select value={interval} onValueChange={(v) => setInterval(v as typeof interval)}>
                <SelectTrigger aria-label="时间粒度">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="hour">小时</SelectItem>
                  <SelectItem value="day">日</SelectItem>
                  <SelectItem value="week">周</SelectItem>
                  <SelectItem value="month">月</SelectItem>
                </SelectContent>
              </Select>
              <Select value={breakdown} onValueChange={setBreakdown}>
                <SelectTrigger aria-label="分组维度">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {BREAKDOWNS.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="grid gap-2 md:grid-cols-[140px_1fr]">
              <Select value={String(days)} onValueChange={(v) => setDays(Number(v))}>
                <SelectTrigger aria-label="时间窗">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="1">近 1 天</SelectItem>
                  <SelectItem value="7">近 7 天</SelectItem>
                  <SelectItem value="30">近 30 天</SelectItem>
                  <SelectItem value="90">近 90 天</SelectItem>
                </SelectContent>
              </Select>
              <Input
                aria-label="过滤条件 JSON"
                placeholder='过滤条件 JSON 数组，如 [{"property":"result","operator":"eq","value":"success"}]'
                value={filtersText}
                onChange={(e) => setFiltersText(e.target.value)}
              />
            </div>
            <div className="flex flex-wrap gap-2">
              <Button type="submit" size="sm" disabled={runQuery.isPending || !selectedEvent}>
                <Play aria-hidden="true" />
                运行查询
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={!runQuery.data || requestExport.isPending}
                onClick={() => {
                  try {
                    requestExport.mutate(buildQuery())
                  } catch (error) {
                    setFormError(friendlyError(error))
                  }
                }}
              >
                <Download aria-hidden="true" />
                申请聚合导出
              </Button>
            </div>
            {formError && <p className="text-xs text-destructive">{formError}</p>}
            {runQuery.isError && (
              <Alert variant="destructive">
                <AlertTitle>查询失败</AlertTitle>
                <AlertDescription>{friendlyError(runQuery.error)}</AlertDescription>
              </Alert>
            )}
            {saveInsight.isError && (
              <p className="text-xs text-destructive">{friendlyError(saveInsight.error)}</p>
            )}
            {exportMessage && (
              <Alert>
                <AlertTitle>导出已申请</AlertTitle>
                <AlertDescription className="break-all">
                  {exportMessage}
                  {exportToken ? ` · 下载凭证：${exportToken}` : ''}
                </AlertDescription>
              </Alert>
            )}
          </form>
        </CardContent>
      </Card>

      {runQuery.isPending && <LoadingBlock rows={3} />}
      {data && (
        <>
          <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
            <Badge variant="outline">时区 {data.timezone}</Badge>
            <Badge variant="outline">数据水位 {formatDateTime(data.as_of)}</Badge>
            <Badge variant="outline">样本量 {formatNumber(data.sample_size)}</Badge>
            <WarningBadges warnings={data.warnings} />
          </div>
          <Card>
            <CardHeader>
              <CardTitle>趋势结果</CardTitle>
              <CardDescription>
                {data.data.event} · {data.data.aggregation} · {data.data.interval}
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-3">
              {data.warnings.includes('no_data') ? (
                <p className="text-sm text-muted-foreground">暂无数据：窗口内没有匹配事件。</p>
              ) : (
                <EChart option={chartOption} ariaLabel="趋势查询结果图" />
              )}
              <div className="overflow-x-auto rounded-lg border">
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>时间桶</TableHead>
                      <TableHead>分组</TableHead>
                      <TableHead className="text-right">值</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {data.data.points.slice(0, 100).map((point, index) => (
                      <TableRow key={`${point.bucket}-${index}`}>
                        <TableCell className="font-mono text-xs">{point.bucket}</TableCell>
                        <TableCell className="font-mono text-xs">
                          {Object.entries(point.dimensions)
                            .map(([k, v]) => `${k}=${v}`)
                            .join(', ') || '全部'}
                        </TableCell>
                        <TableCell className="text-right tabular-nums">
                          {point.value === null ? '—' : point.value.toFixed(4)}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Input
                  aria-label="保存分析名称"
                  placeholder="保存分析名称"
                  value={saveName}
                  onChange={(e) => setSaveName(e.target.value)}
                  className="max-w-xs"
                />
                <Button
                  size="sm"
                  variant="outline"
                  disabled={!saveName.trim() || saveInsight.isPending}
                  onClick={() => {
                    try {
                      saveInsight.mutate({ name: saveName, query: buildQuery() })
                    } catch (error) {
                      setFormError(friendlyError(error))
                    }
                  }}
                >
                  <Save aria-hidden="true" />
                  保存查询
                </Button>
              </div>
            </CardContent>
          </Card>
        </>
      )}

      <Card>
        <CardHeader>
          <CardTitle>已保存分析</CardTitle>
          <CardDescription>保存 query 修订与版本；复制/删除需要分析或管理员权限。</CardDescription>
        </CardHeader>
        <CardContent className="space-y-2">
          {savedQuery.isPending && <LoadingBlock rows={2} />}
          {savedQuery.isError && (
            <ErrorPanel error={savedQuery.error} onRetry={() => void savedQuery.refetch()} />
          )}
          {savedQuery.isSuccess && saved.length === 0 && (
            <p className="text-sm text-muted-foreground">尚无保存的分析。</p>
          )}
          {saved.map((insight) => (
            <div
              key={insight.id}
              className="flex flex-wrap items-center justify-between gap-2 rounded-lg border p-3 text-xs"
            >
              <div className="space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium">{insight.name}</span>
                  <Badge variant="outline">{insight.kind}</Badge>
                  <Badge variant="outline">
                    v{insight.version} / query v{insight.query_version}
                  </Badge>
                </div>
                <p className="text-muted-foreground">
                  更新于 {formatDateTime(insight.updated_at)}
                  {insight.shared ? ' · 已共享' : ''}
                </p>
              </div>
              <div className="flex flex-wrap gap-1">
                {(insight.kind === 'trend' || insight.kind === 'breakdown') && (
                  <Button size="sm" variant="outline" onClick={() => loadSaved(insight)}>
                    载入运行
                  </Button>
                )}
                <Button
                  size="sm"
                  variant="outline"
                  disabled={duplicateInsight.isPending}
                  onClick={() => duplicateInsight.mutate(insight.id)}
                >
                  复制
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={deleteInsight.isPending}
                  onClick={() => {
                    if (window.confirm(`删除保存的分析「${insight.name}」？`)) {
                      deleteInsight.mutate(insight.id)
                    }
                  }}
                >
                  <Trash2 aria-hidden="true" />
                  删除
                </Button>
              </div>
            </div>
          ))}
        </CardContent>
      </Card>
    </div>
  )
}
