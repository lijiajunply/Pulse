import { useMemo, useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, Trash2 } from 'lucide-react'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest } from '@/lib/api'
import {
  formatDateTime,
  formatNumber,
  formatPercent,
  friendlyError,
  isoDaysAgo,
} from '@/lib/format'
import type {
  DataResponse,
  EventDefinition,
  FunnelResponse,
  ListResponse,
  SavedInsight,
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
import { LoadingBlock, PageHeader, WarningBadges } from '@/components/page'

interface FunnelQuery {
  environment_id: string
  application_id?: string
  from: string
  to: string
  steps: Array<{ event: string }>
  unit: string
  window_seconds: number
  strict: boolean
  first_entry: boolean
}

export function FunnelsPage() {
  const { project, env, app } = useProjectContext()
  const queryClient = useQueryClient()
  const definitionsQuery = useQuery({
    queryKey: ['project', project.id, 'definitions'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<EventDefinition>>(`/projects/${project.id}/definitions`, { signal }),
  })
  const events = useMemo(() => {
    const map = new Map<string, EventDefinition>()
    for (const def of definitionsQuery.data?.data ?? []) {
      const prev = map.get(def.event_name)
      if (!prev || def.event_version > prev.event_version) map.set(def.event_name, def)
    }
    return [...map.values()].map((d) => d.event_name).sort()
  }, [definitionsQuery.data])

  const [steps, setSteps] = useState<string[]>(['app_opened', 'screen_viewed'])
  const [unit, setUnit] = useState('installation')
  const [windowHours, setWindowHours] = useState(24)
  const [strict, setStrict] = useState(false)
  const [firstEntry, setFirstEntry] = useState(true)
  const [days, setDays] = useState(7)
  const [saveName, setSaveName] = useState('')
  const [formError, setFormError] = useState<string | null>(null)

  const buildQuery = (): FunnelQuery => {
    const window = isoDaysAgo(days)
    return {
      environment_id: env.id,
      ...(app ? { application_id: app.id } : {}),
      from: window.from,
      to: window.to,
      steps: steps.filter(Boolean).map((event) => ({ event })),
      unit,
      window_seconds: Math.max(1, Math.round(windowHours * 3600)),
      strict,
      first_entry: firstEntry,
    }
  }

  const runQuery = useMutation({
    mutationFn: (query: FunnelQuery) =>
      apiRequest<FunnelResponse>(`/projects/${project.id}/insights/funnels`, {
        method: 'POST',
        body: query,
      }),
    onSuccess: () => setFormError(null),
  })
  const saveInsight = useMutation({
    mutationFn: ({ name, query }: { name: string; query: FunnelQuery }) =>
      apiRequest<DataResponse<SavedInsight>>(`/projects/${project.id}/insights`, {
        method: 'POST',
        body: { name, kind: 'funnel', query },
      }),
    onSuccess: async () => {
      setSaveName('')
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'insights'] })
    },
  })

  const submitRun = (event: FormEvent) => {
    event.preventDefault()
    const query = buildQuery()
    if (query.steps.length < 2) {
      setFormError('漏斗至少需要 2 个步骤')
      return
    }
    setFormError(null)
    runQuery.mutate(query)
  }

  const updateStep = (index: number, value: string) => {
    setSteps((prev) => prev.map((item, i) => (i === index ? value : item)))
  }

  const data = runQuery.data

  return (
    <div className="space-y-5">
      <PageHeader
        title="漏斗分析"
        description="按实例/会话/操作单位、首次入口与 24 小时默认窗口计算步骤转化；严格模式禁止插入非目标业务步骤；按发生时间与序号排序，不把另一次尝试的成功补到前一次。"
      />

      <Card>
        <CardHeader>
          <CardTitle>漏斗定义</CardTitle>
          <CardDescription>步骤顺序即转化顺序；最多 10 步，窗口 1 秒–7 天。</CardDescription>
        </CardHeader>
        <CardContent>
          <form className="space-y-3" onSubmit={submitRun}>
            <div className="space-y-2">
              {steps.map((step, index) => (
                <div key={index} className="flex flex-wrap items-center gap-2">
                  <Badge variant="outline">步骤 {index + 1}</Badge>
                  <Select value={step} onValueChange={(value) => updateStep(index, value)}>
                    <SelectTrigger aria-label={`步骤 ${index + 1} 事件`} className="w-[260px]">
                      <SelectValue placeholder="选择事件" />
                    </SelectTrigger>
                    <SelectContent>
                      {events.map((name) => (
                        <SelectItem key={name} value={name}>
                          {name}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  {steps.length > 2 && (
                    <Button
                      type="button"
                      size="icon-sm"
                      variant="ghost"
                      aria-label={`删除步骤 ${index + 1}`}
                      onClick={() => setSteps((prev) => prev.filter((_, i) => i !== index))}
                    >
                      <Trash2 aria-hidden="true" />
                    </Button>
                  )}
                </div>
              ))}
              {steps.length < 10 && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => setSteps((prev) => [...prev, events[0] ?? ''])}
                >
                  <Plus aria-hidden="true" />
                  添加步骤
                </Button>
              )}
            </div>
            <div className="grid gap-2 md:grid-cols-4">
              <Select value={unit} onValueChange={setUnit}>
                <SelectTrigger aria-label="转化单位">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="installation">安装实例</SelectItem>
                  <SelectItem value="session">会话</SelectItem>
                  <SelectItem value="attempt">操作尝试（attempt_id）</SelectItem>
                </SelectContent>
              </Select>
              <label className="flex items-center gap-2 rounded-md border px-2 text-xs">
                转化窗口（小时）
                <Input
                  type="number"
                  min={1}
                  max={168}
                  value={windowHours}
                  onChange={(e) => setWindowHours(Number(e.target.value))}
                  className="h-7 w-20"
                />
              </label>
              <Select value={String(days)} onValueChange={(v) => setDays(Number(v))}>
                <SelectTrigger aria-label="入口时间窗">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="1">近 1 天</SelectItem>
                  <SelectItem value="7">近 7 天</SelectItem>
                  <SelectItem value="30">近 30 天</SelectItem>
                  <SelectItem value="90">近 90 天</SelectItem>
                </SelectContent>
              </Select>
              <div className="flex flex-wrap items-center gap-3 text-xs">
                <label className="flex items-center gap-1">
                  <input
                    type="checkbox"
                    checked={strict}
                    onChange={(e) => setStrict(e.target.checked)}
                  />
                  严格模式
                </label>
                <label className="flex items-center gap-1">
                  <input
                    type="checkbox"
                    checked={firstEntry}
                    onChange={(e) => setFirstEntry(e.target.checked)}
                  />
                  首次入口
                </label>
              </div>
            </div>
            <Button type="submit" size="sm" disabled={runQuery.isPending}>
              运行漏斗
            </Button>
            {formError && <p className="text-xs text-destructive">{formError}</p>}
            {runQuery.isError && (
              <Alert variant="destructive">
                <AlertTitle>漏斗查询失败</AlertTitle>
                <AlertDescription>{friendlyError(runQuery.error)}</AlertDescription>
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
            <Badge variant="outline">分母 {formatNumber(data.data.denominator)}</Badge>
            <Badge variant="outline">未成熟 {formatNumber(data.data.immature_entries)}</Badge>
            <Badge variant="outline">单位 {data.data.unit}</Badge>
            <Badge variant="outline">{data.data.strict ? '严格模式' : '非严格模式'}</Badge>
            <WarningBadges warnings={data.warnings} />
          </div>
          <Card>
            <CardHeader>
              <CardTitle>步骤转化</CardTitle>
              <CardDescription>
                窗口 {data.data.window_seconds / 3600}{' '}
                小时；显示分母、上步流失、累计转化与中位耗时（秒）。
              </CardDescription>
            </CardHeader>
            <CardContent>
              {data.warnings.includes('no_data') ? (
                <p className="text-sm text-muted-foreground">暂无数据：窗口内没有合格入口。</p>
              ) : (
                <div className="overflow-x-auto rounded-lg border">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>步骤</TableHead>
                        <TableHead>事件</TableHead>
                        <TableHead className="text-right">到达</TableHead>
                        <TableHead className="text-right">累计转化</TableHead>
                        <TableHead className="text-right">上步转化</TableHead>
                        <TableHead className="text-right">上步流失</TableHead>
                        <TableHead className="text-right">中位耗时（上步）</TableHead>
                        <TableHead className="text-right">中位耗时（入口）</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {data.data.steps.map((step) => (
                        <TableRow key={step.index}>
                          <TableCell>{step.index + 1}</TableCell>
                          <TableCell className="font-mono text-xs">{step.event}</TableCell>
                          <TableCell className="text-right tabular-nums">{step.entries}</TableCell>
                          <TableCell className="text-right tabular-nums">
                            {formatPercent(step.conversion_from_start)}
                          </TableCell>
                          <TableCell className="text-right tabular-nums">
                            {step.index === 0 ? '—' : formatPercent(step.conversion_from_previous)}
                          </TableCell>
                          <TableCell className="text-right tabular-nums">
                            {step.index === 0 ? '—' : formatPercent(step.dropoff)}
                          </TableCell>
                          <TableCell className="text-right tabular-nums">
                            {step.median_seconds_from_previous === null
                              ? '—'
                              : `${step.median_seconds_from_previous} s`}
                          </TableCell>
                          <TableCell className="text-right tabular-nums">
                            {step.median_seconds_from_start === null
                              ? '—'
                              : `${step.median_seconds_from_start} s`}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </div>
              )}
              <div className="mt-3 flex flex-wrap items-center gap-2">
                <Input
                  aria-label="保存漏斗名称"
                  placeholder="保存漏斗名称"
                  value={saveName}
                  onChange={(e) => setSaveName(e.target.value)}
                  className="max-w-xs"
                />
                <Button
                  size="sm"
                  variant="outline"
                  disabled={!saveName.trim() || saveInsight.isPending}
                  onClick={() => saveInsight.mutate({ name: saveName, query: buildQuery() })}
                >
                  保存漏斗
                </Button>
                {saveInsight.isError && (
                  <p className="text-xs text-destructive">{friendlyError(saveInsight.error)}</p>
                )}
              </div>
            </CardContent>
          </Card>
        </>
      )}
    </div>
  )
}
