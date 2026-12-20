import { useMemo, useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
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
  ListResponse,
  RetentionResponse,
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

interface RetentionQuery {
  environment_id: string
  application_id?: string
  from: string
  to: string
  start_event: string
  return_event: string
  period: 'day' | 'week'
  days?: number[]
  weeks?: number[]
  unit: string
}

export function RetentionPage() {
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

  const [startEvent, setStartEvent] = useState('app_opened')
  const [returnEvent, setReturnEvent] = useState('screen_viewed')
  const [period, setPeriod] = useState<'day' | 'week'>('day')
  const [offsetsText, setOffsetsText] = useState('1,3,7,14,30')
  const [windowDays, setWindowDays] = useState(30)
  const [unit, setUnit] = useState('installation')
  const [saveName, setSaveName] = useState('')
  const [formError, setFormError] = useState<string | null>(null)

  const buildQuery = (): RetentionQuery => {
    const window = isoDaysAgo(windowDays)
    const values = offsetsText
      .split(',')
      .map((item) => Number(item.trim()))
      .filter((n) => Number.isInteger(n) && n > 0)
    return {
      environment_id: env.id,
      ...(app ? { application_id: app.id } : {}),
      from: window.from,
      to: window.to,
      start_event: startEvent,
      return_event: returnEvent,
      period,
      ...(period === 'day' ? { days: values } : { weeks: values }),
      unit,
    }
  }

  const runQuery = useMutation({
    mutationFn: (query: RetentionQuery) =>
      apiRequest<RetentionResponse>(`/projects/${project.id}/insights/retention`, {
        method: 'POST',
        body: query,
      }),
    onSuccess: () => setFormError(null),
  })
  const saveInsight = useMutation({
    mutationFn: ({ name, query }: { name: string; query: RetentionQuery }) =>
      apiRequest<DataResponse<SavedInsight>>(`/projects/${project.id}/insights`, {
        method: 'POST',
        body: { name, kind: 'retention', query },
      }),
    onSuccess: async () => {
      setSaveName('')
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'insights'] })
    },
  })

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!startEvent || !returnEvent) {
      setFormError('请选择起始事件和回访事件')
      return
    }
    setFormError(null)
    runQuery.mutate(buildQuery())
  }

  const data = runQuery.data
  const offsets = data?.data.offsets ?? []

  return (
    <div className="space-y-5">
      <PageHeader
        title="留存分析"
        description="按首个起始事件的当地日（或周一开始的周）分组；Dn 为第 n 个自然日有回访事件的实例 / 该批起始实例。未成熟日期留空，不把未来留存当作已验证。"
      />

      <Card>
        <CardHeader>
          <CardTitle>留存定义</CardTitle>
          <CardDescription>
            迟到数据由原始事件实时重算，旧组与新组一并修正；时区取项目设置。
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form className="space-y-3" onSubmit={submit}>
            <div className="grid gap-2 md:grid-cols-4">
              <Select value={startEvent} onValueChange={setStartEvent}>
                <SelectTrigger aria-label="起始事件">
                  <SelectValue placeholder="起始事件" />
                </SelectTrigger>
                <SelectContent>
                  {events.map((name) => (
                    <SelectItem key={name} value={name}>
                      {name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Select value={returnEvent} onValueChange={setReturnEvent}>
                <SelectTrigger aria-label="回访事件">
                  <SelectValue placeholder="回访事件" />
                </SelectTrigger>
                <SelectContent>
                  {events.map((name) => (
                    <SelectItem key={name} value={name}>
                      {name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Select
                value={period}
                onValueChange={(value) => {
                  const next = value as 'day' | 'week'
                  setPeriod(next)
                  setOffsetsText(next === 'day' ? '1,3,7,14,30' : '1,2,4')
                }}
              >
                <SelectTrigger aria-label="留存周期">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="day">按日（Dn）</SelectItem>
                  <SelectItem value="week">按周（周一开始）</SelectItem>
                </SelectContent>
              </Select>
              <Select value={unit} onValueChange={setUnit}>
                <SelectTrigger aria-label="留存单位">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="installation">安装实例</SelectItem>
                  <SelectItem value="person">已关联主体（person）</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="grid gap-2 md:grid-cols-3">
              <Input
                aria-label="留存偏移"
                placeholder={period === 'day' ? 'Dn: 1,3,7,14,30' : '周数: 1,2,4'}
                value={offsetsText}
                onChange={(e) => setOffsetsText(e.target.value)}
              />
              <Select
                value={String(windowDays)}
                onValueChange={(value) => setWindowDays(Number(value))}
              >
                <SelectTrigger aria-label="起始窗口">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="7">近 7 天起始</SelectItem>
                  <SelectItem value="30">近 30 天起始</SelectItem>
                  <SelectItem value="60">近 60 天起始</SelectItem>
                  <SelectItem value="90">近 90 天起始</SelectItem>
                </SelectContent>
              </Select>
              <Button type="submit" size="sm" disabled={runQuery.isPending}>
                计算留存
              </Button>
            </div>
            {formError && <p className="text-xs text-destructive">{formError}</p>}
            {runQuery.isError && (
              <Alert variant="destructive">
                <AlertTitle>留存查询失败</AlertTitle>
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
            <Badge variant="outline">样本量 {formatNumber(data.sample_size)}</Badge>
            <Badge variant="outline">成熟队列 {data.data.mature_cohorts}</Badge>
            <Badge variant="outline">未成熟队列 {data.data.immature_cohorts}</Badge>
            <WarningBadges warnings={data.warnings} />
          </div>
          <Card>
            <CardHeader>
              <CardTitle>留存矩阵</CardTitle>
              <CardDescription>
                起始 {data.data.start_event} → 回访 {data.data.return_event} · 周期{' '}
                {data.data.period} · 单位 {data.data.unit}
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              {data.data.cohorts.length === 0 ? (
                <p className="text-sm text-muted-foreground">暂无数据：窗口内没有起始事件。</p>
              ) : (
                <div className="overflow-x-auto rounded-lg border">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>队列</TableHead>
                        <TableHead className="text-right">队列规模</TableHead>
                        {offsets.map((offset) => (
                          <TableHead key={offset} className="text-right">
                            {data.data.period === 'week' ? `W${offset}` : `D${offset}`}
                          </TableHead>
                        ))}
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {data.data.cohorts.map((cohort) => (
                        <TableRow key={cohort.cohort_date}>
                          <TableCell className="font-mono text-xs">{cohort.cohort_date}</TableCell>
                          <TableCell className="text-right tabular-nums">
                            {cohort.cohort_size}
                          </TableCell>
                          {offsets.map((offset) => {
                            const cell = cohort.retention[String(offset)]
                            return (
                              <TableCell key={offset} className="text-right tabular-nums">
                                {!cell || !cell.matured ? (
                                  <span className="text-muted-foreground" title="未成熟，留空">
                                    —
                                  </span>
                                ) : (
                                  <span>
                                    {formatPercent(cell.rate ?? 0)}
                                    <span className="ml-1 text-[10px] text-muted-foreground">
                                      ({cell.returned}/{cohort.cohort_size})
                                    </span>
                                  </span>
                                )}
                              </TableCell>
                            )
                          })}
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </div>
              )}

              <div className="overflow-x-auto rounded-lg border">
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>汇总偏移</TableHead>
                      <TableHead className="text-right">成熟队列</TableHead>
                      <TableHead className="text-right">回访实例</TableHead>
                      <TableHead className="text-right">队列规模</TableHead>
                      <TableHead className="text-right">加权留存率</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {data.data.summary.map((row) => (
                      <TableRow key={row.offset}>
                        <TableCell>
                          {data.data.period === 'week' ? `W${row.offset}` : `D${row.offset}`}
                        </TableCell>
                        <TableCell className="text-right tabular-nums">
                          {row.matured_cohorts}
                        </TableCell>
                        <TableCell className="text-right tabular-nums">{row.returned}</TableCell>
                        <TableCell className="text-right tabular-nums">{row.cohort_size}</TableCell>
                        <TableCell className="text-right tabular-nums">
                          {row.cohort_size === 0 ? '—' : formatPercent(row.rate)}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </div>

              <div className="flex flex-wrap items-center gap-2">
                <Input
                  aria-label="保存留存名称"
                  placeholder="保存留存分析名称"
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
                  保存留存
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
