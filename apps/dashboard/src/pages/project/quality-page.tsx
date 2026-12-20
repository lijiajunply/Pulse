import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { RefreshCw } from 'lucide-react'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest } from '@/lib/api'
import { formatDateTime, formatNumber, formatPercent, isoDaysAgo } from '@/lib/format'
import type { QualityResponse } from '@/lib/types'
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

export function QualityPage() {
  const { project, env, app } = useProjectContext()
  const [days, setDays] = useState(7)
  const [refreshKey, setRefreshKey] = useState(0)
  const window = useMemo(() => isoDaysAgo(days), [days, refreshKey])
  const query = useQuery({
    queryKey: ['project', project.id, 'quality', env.id, app?.id ?? 'all', window.from, window.to],
    queryFn: ({ signal }) =>
      apiRequest<QualityResponse>(`/projects/${project.id}/quality`, {
        signal,
        query: {
          environment_id: env.id,
          ...(app ? { application_id: app.id } : {}),
          from: window.from,
          to: window.to,
        },
      }),
  })
  const data = query.data
  const receive = data?.data.receive
  const noData = data?.warnings.includes('no_data') ?? false

  return (
    <div className="space-y-5">
      <PageHeader
        title="数据质量"
        description="只展示允许的字段名和原因；未声明内容与敏感字段不落库、不写原文日志。"
        actions={
          <>
            <Select value={String(days)} onValueChange={(value) => setDays(Number(value))}>
              <SelectTrigger aria-label="时间窗" className="w-[120px]">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="1">近 1 天</SelectItem>
                <SelectItem value="7">近 7 天</SelectItem>
                <SelectItem value="30">近 30 天</SelectItem>
              </SelectContent>
            </Select>
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                setRefreshKey((key) => key + 1)
                void query.refetch()
              }}
            >
              <RefreshCw aria-hidden="true" />
              刷新
            </Button>
          </>
        }
      />

      <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <Badge variant="outline">时区 {data?.timezone ?? project.timezone}</Badge>
        <Badge variant="outline">数据水位 {formatDateTime(data?.as_of)}</Badge>
        <Badge variant="outline">样本量 {formatNumber(data?.sample_size)}</Badge>
        <WarningBadges warnings={data?.warnings ?? []} />
      </div>

      {query.isPending && <LoadingBlock rows={4} />}
      {query.isError && <ErrorPanel error={query.error} onRetry={() => void query.refetch()} />}
      {data && receive && (
        <>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <StatCard
              label="可解析输入事件"
              value={noData ? '暂无数据' : formatNumber(receive.input)}
              hint="分母：窗口内可解析事件输入数"
            />
            <StatCard
              label="唯一接受"
              value={noData ? '暂无数据' : formatNumber(receive.accepted)}
              hint="首次落库事件"
            />
            <StatCard
              label="重复"
              value={noData ? '暂无数据' : formatNumber(receive.duplicated)}
              suffix={formatPercent(receive.duplicate_rate)}
              hint="重复 ÷ 可解析输入"
            />
            <StatCard
              label="拒绝"
              value={noData ? '暂无数据' : formatNumber(receive.rejected)}
              suffix={formatPercent(receive.rejection_rate)}
              hint="拒绝 ÷ 可解析输入；信封拒绝按请求另计"
            />
          </div>

          <div className="grid gap-4 lg:grid-cols-2">
            <Card>
              <CardHeader>
                <CardTitle>接收延迟</CardTitle>
                <CardDescription>
                  received_at − occurred_at；负值表示客户端时钟偏差。
                </CardDescription>
              </CardHeader>
              <CardContent className="grid grid-cols-3 gap-2 text-sm">
                <div className="rounded-md border p-2">
                  <p className="text-xs text-muted-foreground">样本</p>
                  <p className="font-medium tabular-nums">
                    {formatNumber(data.data.latency_ms.samples)}
                  </p>
                </div>
                <div className="rounded-md border p-2">
                  <p className="text-xs text-muted-foreground">平均</p>
                  <p className="font-medium tabular-nums">
                    {data.data.latency_ms.avg_ms === null
                      ? '—'
                      : `${Math.round(data.data.latency_ms.avg_ms)} ms`}
                  </p>
                </div>
                <div className="rounded-md border p-2">
                  <p className="text-xs text-muted-foreground">P95</p>
                  <p className="font-medium tabular-nums">
                    {data.data.latency_ms.p95_ms === null
                      ? '—'
                      : `${Math.round(data.data.latency_ms.p95_ms)} ms`}
                  </p>
                </div>
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle>拒绝原因</CardTitle>
                <CardDescription>仅展示受控原因码与已登记字段名。</CardDescription>
              </CardHeader>
              <CardContent>
                {receive.reasons.length === 0 ? (
                  <p className="text-sm text-muted-foreground">窗口内没有拒绝记录。</p>
                ) : (
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>原因</TableHead>
                        <TableHead>字段</TableHead>
                        <TableHead className="text-right">次数</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {receive.reasons.map((reason) => (
                        <TableRow key={`${reason.reason}-${reason.field}`}>
                          <TableCell className="font-mono text-xs">{reason.reason}</TableCell>
                          <TableCell className="font-mono text-xs">{reason.field || '—'}</TableCell>
                          <TableCell className="text-right tabular-nums">{reason.count}</TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                )}
              </CardContent>
            </Card>
          </div>
        </>
      )}
    </div>
  )
}
