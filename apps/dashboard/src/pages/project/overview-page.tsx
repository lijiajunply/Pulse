import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import type { EChartsOption } from 'echarts'
import { RefreshCw } from 'lucide-react'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest } from '@/lib/api'
import {
  formatDateTime,
  formatDuration,
  formatNumber,
  formatPercent,
  friendlyError,
  isoDaysAgo,
} from '@/lib/format'
import type { EventDefinition, ListResponse, OverviewResponse } from '@/lib/types'
import { EChart } from '@/components/e-chart'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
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
import { ErrorPanel, LoadingBlock, PageHeader, StatCard, WarningBadges } from '@/components/page'

const HIGHLIGHTS: Record<string, Array<{ label: string; events: string[] }>> = {
  lumaris: [
    { label: '课表可用', events: ['schedule_ready'] },
    { label: '登录完成', events: ['login_completed'] },
    { label: '课程导入', events: ['course_import_completed'] },
    { label: '课程提醒', events: ['course_reminder_changed'] },
    { label: '付款码', events: ['payment_qr_ready', 'payment_qr_failed'] },
    { label: '功能入口', events: ['action_completed'] },
  ],
  marketours: [
    { label: '详情浏览', events: ['post_detail_viewed'] },
    { label: '编辑发布', events: ['post_publish_completed'] },
    { label: '互动', events: ['post_liked', 'comment_created', 'user_followed'] },
    { label: '曝光', events: ['post_exposed'] },
    { label: '注册/登录', events: ['register_completed', 'login_completed'] },
    { label: '可信发帖', events: ['post_created'] },
  ],
}

export function OverviewPage() {
  const { project, env, app } = useProjectContext()
  const [days, setDays] = useState(7)
  const [refreshKey, setRefreshKey] = useState(0)
  const window = useMemo(() => isoDaysAgo(days), [days, refreshKey])

  const overviewQuery = useQuery({
    queryKey: ['project', project.id, 'overview', env.id, app?.id ?? 'all', window.from, window.to],
    queryFn: ({ signal }) =>
      apiRequest<OverviewResponse>(`/projects/${project.id}/overview`, {
        signal,
        query: {
          environment_id: env.id,
          ...(app ? { application_id: app.id } : {}),
          from: window.from,
          to: window.to,
        },
      }),
  })
  const definitionsQuery = useQuery({
    queryKey: ['project', project.id, 'definitions'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<EventDefinition>>(`/projects/${project.id}/definitions`, { signal }),
  })

  const payload = overviewQuery.data
  const data = payload?.data
  const warnings = payload?.warnings ?? []
  const noData = warnings.includes('no_data')

  const chartOption = useMemo<EChartsOption>(() => {
    const series = data?.active.series ?? []
    return {
      animation: false,
      grid: { left: 40, right: 16, top: 20, bottom: 32 },
      tooltip: { trigger: 'axis' },
      xAxis: {
        type: 'category',
        data: series.map((item) => item.date.slice(5)),
        axisLabel: { fontSize: 10 },
      },
      yAxis: { type: 'value', minInterval: 1, axisLabel: { fontSize: 10 } },
      series: [
        {
          type: 'line',
          name: '活跃实例',
          smooth: false,
          symbolSize: 5,
          data: series.map((item) => item.active),
          lineStyle: { width: 2, color: '#52525b' },
          itemStyle: { color: '#52525b' },
          areaStyle: { color: 'rgba(82,82,91,0.12)' },
        },
      ],
    }
  }, [data])

  const definitions = definitionsQuery.data?.data ?? []
  const availableEvents = new Set(definitions.map((def) => def.event_name))
  const featureMap = new Map<string, OverviewResponse['data']['features'][number]>(
    (data?.features ?? []).map((feature) => [feature.event, feature]),
  )
  const highlights = HIGHLIGHTS[project.catalog_template] ?? HIGHLIGHTS.lumaris

  const paymentReady = featureMap.get('payment_qr_ready')?.count ?? 0
  const paymentFailed = featureMap.get('payment_qr_failed')?.count ?? 0
  const paymentKnown = paymentReady + paymentFailed

  return (
    <div className="space-y-5">
      <PageHeader
        title="概览"
        description={`项目 ${project.name} · 环境 ${env.name} · 时区 ${project.timezone}。指标按事件发生时间统计，所有图表显示样本量、分母与数据水位。`}
        actions={
          <>
            <Select value={String(days)} onValueChange={(value) => setDays(Number(value))}>
              <SelectTrigger aria-label="时间窗" className="w-[120px]">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="7">近 7 天</SelectItem>
                <SelectItem value="30">近 30 天</SelectItem>
                <SelectItem value="90">近 90 天</SelectItem>
              </SelectContent>
            </Select>
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                setRefreshKey((key) => key + 1)
                void overviewQuery.refetch()
              }}
            >
              <RefreshCw aria-hidden="true" />
              刷新
            </Button>
          </>
        }
      />

      <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <Badge variant="outline">时区 {payload?.timezone ?? project.timezone}</Badge>
        <Badge variant="outline">数据水位 {formatDateTime(payload?.as_of)}</Badge>
        <Badge variant="outline">样本量 {formatNumber(payload?.sample_size)}</Badge>
        {payload?.aggregation && typeof payload.aggregation.last_run_at === 'string' && (
          <Badge variant="outline">
            最后聚合 {formatDateTime(payload.aggregation.last_run_at)}
          </Badge>
        )}
        <WarningBadges warnings={warnings} />
      </div>

      {overviewQuery.isPending && <LoadingBlock rows={5} />}
      {overviewQuery.isError && (
        <ErrorPanel error={overviewQuery.error} onRetry={() => void overviewQuery.refetch()} />
      )}

      {data && (
        <>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-5">
            <StatCard
              label="DAU"
              value={noData ? '暂无数据' : formatNumber(data.active.dau)}
              hint="最近一个自然日有前台会话/可见页面/主动交互的去重实例"
            />
            <StatCard
              label="WAU"
              value={noData ? '暂无数据' : formatNumber(data.active.wau)}
              hint="截至窗口末 7 个自然日去重实例集合（非日 UV 相加）"
            />
            <StatCard
              label="MAU"
              value={noData ? '暂无数据' : formatNumber(data.active.mau)}
              hint="截至窗口末 30 个自然日去重实例集合（非日 UV 相加）"
            />
            <StatCard
              label="新增实例"
              value={noData ? '暂无数据' : formatNumber(data.active.new_installs)}
              hint="窗口内首次可统计的实例；人数不等于自然人"
            />
            <StatCard
              label="有效样本"
              value={formatNumber(payload?.sample_size)}
              hint="窗口内事件总数；无样本与真实 0 分开标识"
            />
          </div>

          <Card>
            <CardHeader>
              <CardTitle>活跃趋势</CardTitle>
              <CardDescription>按 {payload?.timezone} 自然日统计的去重活跃实例。</CardDescription>
            </CardHeader>
            <CardContent>
              {noData ? (
                <p className="text-sm text-muted-foreground">暂无数据：窗口内没有已入库事件。</p>
              ) : (
                <EChart option={chartOption} ariaLabel="每日活跃实例趋势图" />
              )}
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle>项目重点指标</CardTitle>
              <CardDescription>
                缺事件显示“待接入”而不是 0；付款码在 P0
                仅展示已知终态的展示比例，缺少请求分母不解释为全部访问。
              </CardDescription>
            </CardHeader>
            <CardContent className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
              {highlights.map((item) => {
                const missing = item.events.every((name) => !availableEvents.has(name))
                if (item.label === '付款码') {
                  return (
                    <div key={item.label} className="rounded-lg border p-3">
                      <p className="text-xs text-muted-foreground">{item.label}</p>
                      {missing ? (
                        <Badge variant="secondary">待接入</Badge>
                      ) : (
                        <>
                          <p className="mt-1 font-heading text-xl font-semibold tabular-nums">
                            {noData
                              ? '暂无数据'
                              : paymentKnown > 0
                                ? formatPercent(paymentReady / paymentKnown)
                                : '无终态样本'}
                          </p>
                          <p className="text-xs text-muted-foreground">
                            已知终态 {paymentReady} ready / {paymentFailed} failed；缺少请求分母
                          </p>
                        </>
                      )}
                    </div>
                  )
                }
                const count = item.events.reduce(
                  (sum, name) => sum + (featureMap.get(name)?.count ?? 0),
                  0,
                )
                return (
                  <div key={item.label} className="rounded-lg border p-3">
                    <p className="text-xs text-muted-foreground">{item.label}</p>
                    {missing ? (
                      <Badge variant="secondary">待接入</Badge>
                    ) : (
                      <>
                        <p className="mt-1 font-heading text-xl font-semibold tabular-nums">
                          {noData ? '暂无数据' : formatNumber(count)}
                        </p>
                        <p className="font-mono text-[11px] text-muted-foreground">
                          {item.events.join(' / ')}
                        </p>
                      </>
                    )}
                  </div>
                )
              })}
            </CardContent>
          </Card>

          <div className="grid gap-4 lg:grid-cols-2">
            <Card>
              <CardHeader>
                <CardTitle>版本采用率</CardTitle>
                <CardDescription>
                  窗口内每实例最后一次前台使用版本 / 活跃实例（互斥）。
                </CardDescription>
              </CardHeader>
              <CardContent>
                {data.versions.length === 0 ? (
                  <p className="text-sm text-muted-foreground">暂无数据</p>
                ) : (
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>版本</TableHead>
                        <TableHead className="text-right">实例</TableHead>
                        <TableHead className="text-right">占比</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {data.versions.map((version) => (
                        <TableRow key={version.version}>
                          <TableCell className="font-mono text-xs">{version.version}</TableCell>
                          <TableCell className="text-right tabular-nums">
                            {formatNumber(version.installations)}
                          </TableCell>
                          <TableCell className="text-right tabular-nums">
                            {formatPercent(version.share)}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                )}
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle>质量与性能</CardTitle>
                <CardDescription>
                  接收质量与精确离散分位（P95 为排序后第 ceil(0.95×N) 项）。
                </CardDescription>
              </CardHeader>
              <CardContent className="space-y-3">
                <div className="grid grid-cols-2 gap-2 text-sm">
                  <div className="rounded-md border p-2">
                    <p className="text-xs text-muted-foreground">拒绝率</p>
                    <p className="font-medium tabular-nums">
                      {formatPercent(data.quality.rejection_rate)}（{data.quality.rejected}/
                      {data.quality.input}）
                    </p>
                  </div>
                  <div className="rounded-md border p-2">
                    <p className="text-xs text-muted-foreground">重复率</p>
                    <p className="font-medium tabular-nums">
                      {formatPercent(data.quality.duplicate_rate)}（{data.quality.duplicated}/
                      {data.quality.input}）
                    </p>
                  </div>
                  <div className="rounded-md border p-2">
                    <p className="text-xs text-muted-foreground">P50 操作耗时</p>
                    <p className="font-medium tabular-nums">
                      {formatDuration(data.performance.p50_ms)}
                    </p>
                  </div>
                  <div className="rounded-md border p-2">
                    <p className="text-xs text-muted-foreground">P95 操作耗时</p>
                    <p className="font-medium tabular-nums">
                      {formatDuration(data.performance.p95_ms)}
                    </p>
                  </div>
                </div>
                {data.quality.reasons.length > 0 && (
                  <div className="space-y-1">
                    <p className="text-xs font-medium text-muted-foreground">拒绝原因（Top）</p>
                    {data.quality.reasons.slice(0, 5).map((reason) => (
                      <p key={`${reason.reason}-${reason.field}`} className="font-mono text-xs">
                        {reason.reason}
                        {reason.field ? ` · ${reason.field}` : ''}：{reason.count}
                      </p>
                    ))}
                  </div>
                )}
              </CardContent>
            </Card>
          </div>

          <Card>
            <CardHeader>
              <CardTitle>功能与事件计数</CardTitle>
              <CardDescription>
                按事件发生时间和定义版本统计；业务成功不等于功能成功。
              </CardDescription>
            </CardHeader>
            <CardContent>
              {data.features.length === 0 ? (
                <p className="text-sm text-muted-foreground">暂无数据</p>
              ) : (
                <div className="overflow-x-auto rounded-lg border">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>事件</TableHead>
                        <TableHead className="text-right">次数</TableHead>
                        <TableHead className="text-right">实例</TableHead>
                        <TableHead className="text-right">成功</TableHead>
                        <TableHead className="text-right">失败</TableHead>
                        <TableHead className="text-right">耗时样本</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {data.features.slice(0, 15).map((feature) => (
                        <TableRow key={feature.event}>
                          <TableCell className="font-mono text-xs">{feature.event}</TableCell>
                          <TableCell className="text-right tabular-nums">{feature.count}</TableCell>
                          <TableCell className="text-right tabular-nums">
                            {feature.installations}
                          </TableCell>
                          <TableCell className="text-right tabular-nums">
                            {feature.success}
                          </TableCell>
                          <TableCell className="text-right tabular-nums">
                            {feature.failed}
                          </TableCell>
                          <TableCell className="text-right tabular-nums">
                            {feature.sample_size}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </div>
              )}
            </CardContent>
          </Card>

          {definitionsQuery.isError && (
            <p className="text-xs text-muted-foreground">
              事件定义读取失败：{friendlyError(definitionsQuery.error)}
              （重点指标缺口判断可能不完整）
            </p>
          )}
        </>
      )}
    </div>
  )
}
