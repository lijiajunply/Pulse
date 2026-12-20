import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { RefreshCw } from 'lucide-react'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest } from '@/lib/api'
import { formatDateTime, formatDuration, formatNumber, isoDaysAgo } from '@/lib/format'
import type { PerformanceResponse } from '@/lib/types'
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
import { ErrorPanel, LoadingBlock, PageHeader, StatCard, WarningBadges } from '@/components/page'

export function PerformancePage() {
  const { project, env, app } = useProjectContext()
  const [days, setDays] = useState(7)
  const [eventFilter, setEventFilter] = useState('')
  const [refreshKey, setRefreshKey] = useState(0)
  const window = useMemo(() => isoDaysAgo(days), [days, refreshKey])
  const query = useQuery({
    queryKey: [
      'project',
      project.id,
      'performance',
      env.id,
      app?.id ?? 'all',
      window.from,
      window.to,
      eventFilter,
    ],
    queryFn: ({ signal }) =>
      apiRequest<PerformanceResponse>(`/projects/${project.id}/performance`, {
        signal,
        query: {
          environment_id: env.id,
          ...(app ? { application_id: app.id } : {}),
          from: window.from,
          to: window.to,
          ...(eventFilter.trim() ? { event: eventFilter.trim() } : {}),
        },
      }),
  })
  const data = query.data
  const noData = data?.warnings.includes('no_data') ?? false

  return (
    <div className="space-y-5">
      <PageHeader
        title="性能"
        description="使用 duration_ms 有效样本，按版本与来源分组；P50/P95 为精确离散分位（排序后第 ceil(p×N) 项），不平均各日 P95。"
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

      <div className="flex flex-wrap items-center gap-2">
        <Input
          aria-label="按事件筛选性能"
          placeholder="按事件名筛选"
          value={eventFilter}
          onChange={(event) => setEventFilter(event.target.value)}
          className="max-w-xs"
        />
        <Badge variant="outline">时区 {data?.timezone ?? project.timezone}</Badge>
        <Badge variant="outline">数据水位 {formatDateTime(data?.as_of)}</Badge>
        <Badge variant="outline">样本量 {formatNumber(data?.sample_size)}</Badge>
        <WarningBadges warnings={data?.warnings ?? []} />
      </div>

      {query.isPending && <LoadingBlock />}
      {query.isError && <ErrorPanel error={query.error} onRetry={() => void query.refetch()} />}
      {data && (
        <>
          <div className="grid gap-3 sm:grid-cols-3">
            <StatCard
              label="P50 操作耗时"
              value={noData ? '暂无数据' : formatDuration(data.data.summary.p50_ms)}
              hint={`样本 ${formatNumber(data.data.summary.samples)}`}
            />
            <StatCard
              label="P95 操作耗时"
              value={noData ? '暂无数据' : formatDuration(data.data.summary.p95_ms)}
              hint="精确分位，失败终态另列"
            />
            <StatCard
              label="耗时样本"
              value={noData ? '暂无数据' : formatNumber(data.data.summary.samples)}
              hint="缺失耗时的记录不参与分位"
            />
          </div>

          <Card>
            <CardHeader>
              <CardTitle>分组性能</CardTitle>
              <CardDescription>
                按事件、平台、版本与结果分组；样本不足时不评价升降。
              </CardDescription>
            </CardHeader>
            <CardContent>
              {data.data.groups.length === 0 ? (
                <p className="text-sm text-muted-foreground">
                  没有符合条件且带 duration_ms 的样本。
                </p>
              ) : (
                <div className="overflow-x-auto rounded-lg border">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>事件</TableHead>
                        <TableHead>平台</TableHead>
                        <TableHead>版本</TableHead>
                        <TableHead>结果</TableHead>
                        <TableHead className="text-right">样本</TableHead>
                        <TableHead className="text-right">P50</TableHead>
                        <TableHead className="text-right">P95</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {data.data.groups.map((group) => (
                        <TableRow
                          key={`${group.event}-${group.platform}-${group.version}-${group.result}`}
                        >
                          <TableCell className="font-mono text-xs">{group.event}</TableCell>
                          <TableCell>{group.platform}</TableCell>
                          <TableCell>{group.version}</TableCell>
                          <TableCell>{group.result || '—'}</TableCell>
                          <TableCell className="text-right tabular-nums">{group.samples}</TableCell>
                          <TableCell className="text-right tabular-nums">
                            {formatDuration(group.p50_ms)}
                          </TableCell>
                          <TableCell className="text-right tabular-nums">
                            {formatDuration(group.p95_ms)}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </div>
              )}
            </CardContent>
          </Card>
        </>
      )}
    </div>
  )
}
