import { useState, type FormEvent } from 'react'
import { useMutation } from '@tanstack/react-query'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest } from '@/lib/api'
import { formatDateTime, friendlyError, isoDaysAgo } from '@/lib/format'
import type { PathResponse } from '@/lib/types'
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
import { LoadingBlock, PageHeader, WarningBadges } from '@/components/page'

export function PathsPage() {
  const { project, env, app } = useProjectContext()
  const [eventsText, setEventsText] = useState('screen_viewed')
  const [depth, setDepth] = useState(5)
  const [minSupport, setMinSupport] = useState(0)
  const [days, setDays] = useState(7)
  const [formError, setFormError] = useState<string | null>(null)

  const run = useMutation({
    mutationFn: (body: Record<string, unknown>) =>
      apiRequest<PathResponse>(`/projects/${project.id}/insights/paths`, { method: 'POST', body }),
    onSuccess: () => setFormError(null),
  })

  const submit = (e: FormEvent) => {
    e.preventDefault()
    const window = isoDaysAgo(days)
    const events = eventsText
      .split(',')
      .map((v) => v.trim())
      .filter(Boolean)
    if (events.length === 0) {
      setFormError('至少指定一个事件')
      return
    }
    if (depth < 1 || depth > 10) {
      setFormError('路径深度必须在 1–10 之间')
      return
    }
    setFormError(null)
    run.mutate({
      environment_id: env.id,
      ...(app ? { application_id: app.id } : {}),
      from: window.from,
      to: window.to,
      events,
      depth,
      min_support: minSupport,
    })
  }

  const data = run.data
  return (
    <div className="space-y-5">
      <PageHeader
        title="路径分析"
        description="同会话可见页面与指定操作路径：连续相同节点折叠，默认深度 5、最多 10，低频分支并入“其他”；末端仅为最后观察点，不推断用户主动退出。"
      />
      <Card>
        <CardHeader>
          <CardTitle>路径定义</CardTitle>
          <CardDescription>
            仅使用固定页面名/已登记事件与操作 ID，不上传动态路由或业务内容。
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form className="space-y-3" onSubmit={submit}>
            <div className="grid gap-2 md:grid-cols-4">
              <Input
                aria-label="路径事件列表"
                placeholder="事件，逗号分隔（默认 screen_viewed）"
                value={eventsText}
                onChange={(e) => setEventsText(e.target.value)}
              />
              <Input
                aria-label="路径深度"
                type="number"
                min={1}
                max={10}
                value={depth}
                onChange={(e) => setDepth(Number(e.target.value))}
              />
              <Input
                aria-label="低频合并阈值"
                type="number"
                min={0}
                value={minSupport}
                onChange={(e) => setMinSupport(Number(e.target.value))}
                title="0 表示默认按总会话数 1% 向上取整，至少 1"
              />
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
            </div>
            <Button type="submit" size="sm" disabled={run.isPending}>
              计算路径
            </Button>
            {formError && <p className="text-xs text-destructive">{formError}</p>}
            {run.isError && (
              <Alert variant="destructive">
                <AlertTitle>路径查询失败</AlertTitle>
                <AlertDescription>{friendlyError(run.error)}</AlertDescription>
              </Alert>
            )}
          </form>
        </CardContent>
      </Card>

      {run.isPending && <LoadingBlock rows={3} />}
      {data && (
        <>
          <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
            <Badge variant="outline">时区 {data.timezone}</Badge>
            <Badge variant="outline">数据水位 {formatDateTime(data.as_of)}</Badge>
            <Badge variant="outline">会话 {data.data.sessions}</Badge>
            <Badge variant="outline">样本量 {data.sample_size}</Badge>
            <Badge variant="outline">低频阈值 {data.data.min_support}</Badge>
            <Badge variant="outline">合并会话 {data.data.low_frequency_merged}</Badge>
            <WarningBadges warnings={data.warnings} />
          </div>
          <Card>
            <CardHeader>
              <CardTitle>路径排行</CardTitle>
              <CardDescription>{data.data.last_observation_note}</CardDescription>
            </CardHeader>
            <CardContent>
              {data.data.paths.length === 0 ? (
                <p className="text-sm text-muted-foreground">
                  暂无路径数据：窗口内没有同会话的可见页面或指定操作。
                </p>
              ) : (
                <div className="overflow-x-auto rounded-lg border">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>#</TableHead>
                        <TableHead>路径（节点序列）</TableHead>
                        <TableHead className="text-right">会话数</TableHead>
                        <TableHead className="text-right">占比</TableHead>
                        <TableHead>备注</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {data.data.paths.map((path, index) => (
                        <TableRow key={`${index}-${path.steps.join('>')}`}>
                          <TableCell>{index + 1}</TableCell>
                          <TableCell className="font-mono text-xs">
                            {path.steps.join(' → ')}
                          </TableCell>
                          <TableCell className="text-right tabular-nums">{path.count}</TableCell>
                          <TableCell className="text-right tabular-nums">
                            {(path.share * 100).toFixed(1)}%
                          </TableCell>
                          <TableCell>
                            {path.merged_to_other ? <Badge variant="outline">低频合并</Badge> : '—'}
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
