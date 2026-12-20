import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { RefreshCw } from 'lucide-react'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest } from '@/lib/api'
import { formatDateTime, formatNumber, formatPercent, isoDaysAgo } from '@/lib/format'
import type { VersionsResponse } from '@/lib/types'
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
import { ErrorPanel, LoadingBlock, PageHeader, WarningBadges } from '@/components/page'

export function VersionsPage() {
  const { project, env, app } = useProjectContext()
  const [days, setDays] = useState(7)
  const [refreshKey, setRefreshKey] = useState(0)
  const window = useMemo(() => isoDaysAgo(days), [days, refreshKey])
  const query = useQuery({
    queryKey: ['project', project.id, 'versions', env.id, app?.id ?? 'all', window.from, window.to],
    queryFn: ({ signal }) =>
      apiRequest<VersionsResponse>(`/projects/${project.id}/versions/compare`, {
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

  return (
    <div className="space-y-5">
      <PageHeader
        title="版本采用"
        description="统计窗内每实例最后一次前台使用的版本 / 活跃实例，确保互斥；不同版本占比之和为 100%。平台与窗口同口径对比。"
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
        <Badge variant="outline">活跃实例 {formatNumber(data?.data.active_installations)}</Badge>
        <WarningBadges warnings={data?.warnings ?? []} />
      </div>

      {query.isPending && <LoadingBlock />}
      {query.isError && <ErrorPanel error={query.error} onRetry={() => void query.refetch()} />}
      {data && (
        <Card>
          <CardHeader>
            <CardTitle>版本采用率</CardTitle>
            <CardDescription>分母：窗口内活跃实例数。</CardDescription>
          </CardHeader>
          <CardContent className="space-y-3">
            {data.data.versions.length === 0 ? (
              <p className="text-sm text-muted-foreground">窗口内暂无活跃实例版本数据。</p>
            ) : (
              <>
                {data.data.versions.map((version) => (
                  <div key={version.version} className="space-y-1">
                    <div className="flex items-center justify-between gap-2 text-xs">
                      <span className="font-mono">{version.version}</span>
                      <span className="tabular-nums">
                        {formatNumber(version.installations)} 实例 · {formatPercent(version.share)}
                      </span>
                    </div>
                    <div className="h-2 overflow-hidden rounded-full bg-muted">
                      <div
                        className="h-full rounded-full bg-primary"
                        style={{ width: `${Math.min(100, version.share * 100)}%` }}
                      />
                    </div>
                  </div>
                ))}
                <div className="overflow-x-auto rounded-lg border">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>版本</TableHead>
                        <TableHead className="text-right">活跃实例</TableHead>
                        <TableHead className="text-right">采用率</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {data.data.versions.map((version) => (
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
                </div>
              </>
            )}
          </CardContent>
        </Card>
      )}
    </div>
  )
}
