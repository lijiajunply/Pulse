import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { RefreshCw, Trash2 } from 'lucide-react'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest } from '@/lib/api'
import { formatDateTime, formatNumber, friendlyError } from '@/lib/format'
import type {
  AlertEvent,
  AlertRule,
  CapacityResponse,
  DataResponse,
  ListResponse,
} from '@/lib/types'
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
import { ErrorPanel, LoadingBlock, PageHeader, StatCard } from '@/components/page'

function bytes(value: number | null | undefined): string {
  if (value === null || value === undefined) return '—'
  if (value < 1024) return `${value} B`
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KiB`
  if (value < 1024 * 1024 * 1024) return `${(value / 1024 / 1024).toFixed(1)} MiB`
  return `${(value / 1024 / 1024 / 1024).toFixed(2)} GiB`
}

function observedLabel(rule: AlertRule, value: number | undefined): string {
  if (value === undefined) return '—'
  if (rule.rule_type === 'rejection_rate') return `${(value * 100).toFixed(2)}%`
  if (rule.rule_type === 'aggregation_lag') return `${value.toFixed(1)} 分钟`
  return `${value.toFixed(1)}%`
}

export function AlertsPage() {
  const { project, env } = useProjectContext()
  const queryClient = useQueryClient()
  const [message, setMessage] = useState<string | null>(null)
  const [actionError, setActionError] = useState<string | null>(null)

  const alertsQuery = useQuery({
    queryKey: ['project', project.id, 'alerts'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<AlertRule>>(`/projects/${project.id}/alerts`, { signal }),
  })
  const eventsQuery = useQuery({
    queryKey: ['project', project.id, 'alert-events'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<AlertEvent>>(`/projects/${project.id}/alerts/events`, {
        signal,
        query: { limit: 30 },
      }),
  })
  const capacityQuery = useQuery({
    queryKey: ['project', project.id, 'capacity'],
    queryFn: ({ signal }) =>
      apiRequest<CapacityResponse>(`/projects/${project.id}/capacity`, { signal }),
    refetchInterval: 30_000,
  })

  const [name, setName] = useState('')
  const [ruleType, setRuleType] = useState<'rejection_rate' | 'aggregation_lag' | 'storage_usage'>(
    'rejection_rate',
  )
  const [threshold, setThreshold] = useState('0.05')
  const [windows, setWindows] = useState('2')
  const [cooldown, setCooldown] = useState('30')
  const [envId, setEnvId] = useState(env.id)
  const [error, setError] = useState<string | null>(null)

  const createRule = useMutation({
    mutationFn: () =>
      apiRequest<DataResponse<AlertRule>>(`/projects/${project.id}/alerts`, {
        method: 'POST',
        body: {
          name: name || ruleType,
          rule_type: ruleType,
          threshold: Number(threshold),
          windows: Number(windows),
          cooldown_minutes: Number(cooldown),
          environment_id: envId || undefined,
        },
      }),
    onSuccess: async () => {
      setName('')
      setError(null)
      setMessage('告警规则已创建')
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'alerts'] })
    },
    onError: (err) => {
      setError(friendlyError(err))
      setActionError(friendlyError(err))
    },
  })
  const toggleRule = useMutation({
    mutationFn: (rule: AlertRule) =>
      apiRequest<DataResponse<AlertRule>>(`/projects/${project.id}/alerts/${rule.id}`, {
        method: 'PATCH',
        body: { enabled: !rule.enabled },
      }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'alerts'] })
    },
    onError: (err) => setActionError(friendlyError(err)),
  })
  const deleteRule = useMutation({
    mutationFn: (id: string) =>
      apiRequest<void>(`/projects/${project.id}/alerts/${id}`, { method: 'DELETE' }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'alerts'] })
    },
    onError: (err) => setActionError(friendlyError(err)),
  })

  const submit = (e: FormEvent) => {
    e.preventDefault()
    createRule.mutate()
  }

  const rules = alertsQuery.data?.data ?? []
  const events = eventsQuery.data?.data ?? []
  const cap = capacityQuery.data?.data

  return (
    <div className="space-y-5">
      <PageHeader
        title="告警与容量"
        description="连续两个 5 分钟窗口各 ≥100 样本且拒绝率超阈值触发；聚合落后与存储使用独立告警；冷却 30 分钟，连续两个健康窗口恢复。告警只含受控指标与链接。"
        actions={
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              void alertsQuery.refetch()
              void eventsQuery.refetch()
              void capacityQuery.refetch()
            }}
          >
            <RefreshCw aria-hidden="true" />
            刷新
          </Button>
        }
      />

      {actionError && (
        <Alert variant="destructive">
          <AlertTitle>操作失败</AlertTitle>
          <AlertDescription>{actionError}</AlertDescription>
        </Alert>
      )}
      {message && (
        <Alert>
          <AlertTitle>提示</AlertTitle>
          <AlertDescription>{message}</AlertDescription>
        </Alert>
      )}

      <Card>
        <CardHeader>
          <CardTitle>容量与运行指标（自动刷新 30s）</CardTitle>
          <CardDescription>仅展示受控计数与聚合资源指标；不包含原始载荷与凭据。</CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          {capacityQuery.isPending && <LoadingBlock rows={2} />}
          {capacityQuery.isError && (
            <ErrorPanel error={capacityQuery.error} onRetry={() => void capacityQuery.refetch()} />
          )}
          {cap && (
            <>
              <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
                <StatCard label="项目事件数" value={formatNumber(cap.event_count)} />
                <StatCard label="近 30 天事件" value={formatNumber(cap.events_30d)} />
                <StatCard label="估算事件字节" value={bytes(cap.estimated_event_bytes)} />
                <StatCard label="数据库总大小" value={bytes(cap.database_bytes)} />
                <StatCard label="索引大小" value={bytes(cap.index_bytes)} />
                <StatCard label="WAL 字节" value={bytes(cap.wal_bytes)} />
                <StatCard label="积压脏窗口" value={formatNumber(cap.queue_depth)} />
                <StatCard label="最老待处理" value={`${cap.oldest_pending_seconds.toFixed(0)} s`} />
                <StatCard
                  label="接收延迟 P95"
                  value={
                    cap.ingest_latency_p95_ms === null
                      ? '—'
                      : `${Math.round(cap.ingest_latency_p95_ms)} ms`
                  }
                />
                <StatCard
                  label="事件耗时 P95"
                  value={
                    cap.event_duration_p95_ms === null
                      ? '—'
                      : `${Math.round(cap.event_duration_p95_ms)} ms`
                  }
                />
                <StatCard
                  label="连接池（使用/最大）"
                  value={`${cap.connections.in_use ?? 0} / ${cap.connections.max_open ?? 0}`}
                  hint={`idle ${cap.connections.idle ?? 0} · wait ${cap.connections.wait_count ?? 0}`}
                />
                <StatCard
                  label="每百万事件估算成本"
                  value={`$${cap.cost.estimated_usd.toFixed(2)}`}
                  hint={cap.cost.basis}
                />
              </div>
              <p className="text-xs text-muted-foreground">
                测量时间 {formatDateTime(cap.measured_at)}
                ；WAL/连接池为当前实例值，预算隔离按项目分别核算。
              </p>
            </>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>新建告警规则</CardTitle>
          <CardDescription>阈值：拒绝率填 0–1；聚合落后填分钟；存储使用填百分比。</CardDescription>
        </CardHeader>
        <CardContent>
          <form className="space-y-3" onSubmit={submit}>
            <div className="grid gap-2 md:grid-cols-4">
              <Input
                aria-label="规则名称"
                placeholder="规则名称（可选）"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
              <Select
                value={ruleType}
                onValueChange={(v) => {
                  const next = v as typeof ruleType
                  setRuleType(next)
                  setThreshold(
                    next === 'rejection_rate' ? '0.05' : next === 'aggregation_lag' ? '15' : '80',
                  )
                }}
              >
                <SelectTrigger aria-label="规则类型">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="rejection_rate">拒绝率</SelectItem>
                  <SelectItem value="aggregation_lag">聚合落后</SelectItem>
                  <SelectItem value="storage_usage">存储使用率</SelectItem>
                </SelectContent>
              </Select>
              <Select value={envId} onValueChange={setEnvId}>
                <SelectTrigger aria-label="环境范围">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="">项目全部环境</SelectItem>
                  <SelectItem value={env.id}>{env.name}（当前）</SelectItem>
                </SelectContent>
              </Select>
              <Input
                aria-label="阈值"
                type="number"
                step="0.01"
                value={threshold}
                onChange={(e) => setThreshold(e.target.value)}
              />
            </div>
            <div className="grid gap-2 md:grid-cols-3">
              <Input
                aria-label="连续窗口数"
                type="number"
                min={1}
                max={12}
                value={windows}
                onChange={(e) => setWindows(e.target.value)}
              />
              <Input
                aria-label="冷却分钟"
                type="number"
                min={0}
                max={1440}
                value={cooldown}
                onChange={(e) => setCooldown(e.target.value)}
              />
              <Button type="submit" size="sm" disabled={createRule.isPending}>
                创建规则
              </Button>
            </div>
            {error && <p className="text-xs text-destructive">{error}</p>}
          </form>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>告警规则与状态</CardTitle>
          <CardDescription>状态由 Worker 每 5 分钟窗口评估持久化；支持启用/停用。</CardDescription>
        </CardHeader>
        <CardContent>
          {alertsQuery.isPending && <LoadingBlock rows={2} />}
          {alertsQuery.isError && <ErrorPanel error={alertsQuery.error} />}
          {alertsQuery.isSuccess && rules.length === 0 && (
            <p className="text-sm text-muted-foreground">尚未配置告警规则。</p>
          )}
          {rules.length > 0 && (
            <div className="overflow-x-auto rounded-lg border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>名称</TableHead>
                    <TableHead>类型</TableHead>
                    <TableHead className="text-right">阈值</TableHead>
                    <TableHead className="text-right">窗口/冷却</TableHead>
                    <TableHead>状态</TableHead>
                    <TableHead className="text-right">最近观测</TableHead>
                    <TableHead />
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {rules.map((rule) => (
                    <TableRow key={rule.id}>
                      <TableCell className="font-medium">{rule.name || rule.rule_type}</TableCell>
                      <TableCell className="font-mono text-xs">{rule.rule_type}</TableCell>
                      <TableCell className="text-right tabular-nums">{rule.threshold}</TableCell>
                      <TableCell className="text-right text-xs">
                        {rule.windows} 窗 / {rule.cooldown_minutes} 分
                      </TableCell>
                      <TableCell>
                        <Badge
                          variant={
                            rule.state?.status === 'firing'
                              ? 'destructive'
                              : rule.state?.status === 'recovered'
                                ? 'default'
                                : 'outline'
                          }
                        >
                          {rule.state?.status ?? 'unknown'}
                        </Badge>
                      </TableCell>
                      <TableCell className="text-right text-xs tabular-nums">
                        {rule.state?.last_observed === undefined
                          ? '—'
                          : observedLabel(rule, rule.state.last_observed)}
                        {rule.state?.last_sample !== undefined
                          ? ` / 样本 ${rule.state.last_sample}`
                          : ''}
                      </TableCell>
                      <TableCell className="text-right">
                        <div className="flex justify-end gap-1">
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={toggleRule.isPending}
                            onClick={() => toggleRule.mutate(rule)}
                          >
                            {rule.enabled ? '停用' : '启用'}
                          </Button>
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={deleteRule.isPending}
                            onClick={() => {
                              if (
                                window.confirm(`删除告警规则「${rule.name || rule.rule_type}」？`)
                              ) {
                                deleteRule.mutate(rule.id)
                              }
                            }}
                          >
                            <Trash2 aria-hidden="true" />
                          </Button>
                        </div>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>告警事件</CardTitle>
          <CardDescription>仅保存受控指标、阈值、样本量与窗口边界，不含用户载荷。</CardDescription>
        </CardHeader>
        <CardContent>
          {eventsQuery.isPending && <LoadingBlock rows={2} />}
          {eventsQuery.isSuccess && events.length === 0 && (
            <p className="text-sm text-muted-foreground">尚无告警触发或恢复事件。</p>
          )}
          {events.length > 0 && (
            <div className="overflow-x-auto rounded-lg border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>时间</TableHead>
                    <TableHead>事件</TableHead>
                    <TableHead>指标</TableHead>
                    <TableHead className="text-right">观测/阈值</TableHead>
                    <TableHead className="text-right">样本</TableHead>
                    <TableHead>窗口</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {events.map((event) => (
                    <TableRow key={event.id}>
                      <TableCell>{formatDateTime(event.created_at)}</TableCell>
                      <TableCell>
                        <Badge
                          variant={event.event_type === 'triggered' ? 'destructive' : 'default'}
                        >
                          {event.event_type}
                        </Badge>
                      </TableCell>
                      <TableCell className="font-mono text-xs">{event.metric}</TableCell>
                      <TableCell className="text-right tabular-nums">
                        {event.observed.toFixed(3)} / {event.threshold}
                      </TableCell>
                      <TableCell className="text-right tabular-nums">{event.sample}</TableCell>
                      <TableCell className="text-xs text-muted-foreground">
                        {formatDateTime(event.window_start)} – {formatDateTime(event.window_end)}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  )
}
