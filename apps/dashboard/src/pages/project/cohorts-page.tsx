import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Trash2 } from 'lucide-react'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest } from '@/lib/api'
import { formatDateTime, formatNumber, friendlyError } from '@/lib/format'
import type {
  Cohort,
  CohortEvaluation,
  DataResponse,
  EventDefinition,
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
import { LoadingBlock, PageHeader, WarningBadges } from '@/components/page'

export function CohortsPage() {
  const { project, env, app } = useProjectContext()
  const queryClient = useQueryClient()
  const definitionsQuery = useQuery({
    queryKey: ['project', project.id, 'definitions'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<EventDefinition>>(`/projects/${project.id}/definitions`, { signal }),
  })
  const cohortsQuery = useQuery({
    queryKey: ['project', project.id, 'cohorts'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<Cohort>>(`/projects/${project.id}/cohorts`, { signal }),
  })
  const events = [...new Set((definitionsQuery.data?.data ?? []).map((d) => d.event_name))].sort()
  const [name, setName] = useState('')
  const [eventName, setEventName] = useState('app_opened')
  const [minCount, setMinCount] = useState(1)
  const [unit, setUnit] = useState('installation')
  const [filtersText, setFiltersText] = useState('[]')
  const [formError, setFormError] = useState<string | null>(null)
  const [evaluations, setEvaluations] = useState<Record<string, CohortEvaluation>>({})

  const createCohort = useMutation({
    mutationFn: async () => {
      const filters = JSON.parse(filtersText || '[]') as unknown
      if (!Array.isArray(filters)) throw new Error('filters 必须是 JSON 数组')
      return apiRequest<DataResponse<Cohort>>(`/projects/${project.id}/cohorts`, {
        method: 'POST',
        body: {
          name,
          definition: {
            environment_id: env.id,
            ...(app ? { application_id: app.id } : {}),
            event: eventName,
            filters,
            min_count: minCount,
            unit,
          },
        },
      })
    },
    onSuccess: async () => {
      setName('')
      setFormError(null)
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'cohorts'] })
    },
    onError: (err) => setFormError(friendlyError(err)),
  })

  const evaluate = useMutation({
    mutationFn: (cohortId: string) =>
      apiRequest<CohortEvaluation>(`/projects/${project.id}/cohorts/${cohortId}/evaluate`, {
        method: 'POST',
      }),
    onSuccess: (res, cohortId) => {
      setEvaluations((prev) => ({ ...prev, [cohortId]: res }))
    },
  })

  const deleteCohort = useMutation({
    mutationFn: (id: string) =>
      apiRequest<void>(`/projects/${project.id}/cohorts/${id}`, { method: 'DELETE' }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'cohorts'] })
    },
  })

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!name.trim()) {
      setFormError('分群名称必填')
      return
    }
    try {
      JSON.parse(filtersText || '[]')
    } catch {
      setFormError('filters 必须是合法 JSON 数组')
      return
    }
    createCohort.mutate()
  }

  const cohorts = cohortsQuery.data?.data ?? []

  return (
    <div className="space-y-5">
      <PageHeader
        title="可关联分群"
        description="分群保存版本、范围与事件条件；成员按当前存活事件动态计算，主体删除或到期清理后自动扣减，不存储可回溯原始载荷。"
      />

      <Card>
        <CardHeader>
          <CardTitle>新建分群</CardTitle>
          <CardDescription>
            {'条件示例：[{"property":"result","operator":"eq","value":"success"}]'}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form className="space-y-3" onSubmit={submit}>
            <div className="grid gap-2 md:grid-cols-4">
              <Input
                aria-label="分群名称"
                placeholder="分群名称"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
              <Select value={eventName} onValueChange={setEventName}>
                <SelectTrigger aria-label="分群事件">
                  <SelectValue placeholder="事件" />
                </SelectTrigger>
                <SelectContent>
                  {events.map((ev) => (
                    <SelectItem key={ev} value={ev}>
                      {ev}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Input
                aria-label="最少事件次数"
                type="number"
                min={1}
                value={minCount}
                onChange={(e) => setMinCount(Math.max(1, Number(e.target.value)))}
              />
              <Select value={unit} onValueChange={setUnit}>
                <SelectTrigger aria-label="分群单位">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="installation">安装实例</SelectItem>
                  <SelectItem value="person">已关联主体</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <Input
              aria-label="分群过滤 JSON"
              placeholder="filters JSON 数组，默认 []"
              value={filtersText}
              onChange={(e) => setFiltersText(e.target.value)}
            />
            {formError && <p className="text-xs text-destructive">{formError}</p>}
            {createCohort.isError && (
              <Alert variant="destructive">
                <AlertTitle>创建失败</AlertTitle>
                <AlertDescription>{friendlyError(createCohort.error)}</AlertDescription>
              </Alert>
            )}
            <Button type="submit" size="sm" disabled={createCohort.isPending}>
              保存分群
            </Button>
          </form>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>已保存分群</CardTitle>
          <CardDescription>
            评估显示版本、分母与警告；不得将已识别主体解释为全部自然人。
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          {cohortsQuery.isPending && <LoadingBlock rows={2} />}
          {cohortsQuery.isError && (
            <p className="text-xs text-destructive">{friendlyError(cohortsQuery.error)}</p>
          )}
          {cohortsQuery.isSuccess && cohorts.length === 0 && (
            <p className="text-sm text-muted-foreground">尚无分群。</p>
          )}
          {cohorts.length > 0 && (
            <div className="overflow-x-auto rounded-lg border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>名称</TableHead>
                    <TableHead>事件</TableHead>
                    <TableHead>版本</TableHead>
                    <TableHead>最近评估</TableHead>
                    <TableHead />
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {cohorts.map((cohort) => {
                    const def = cohort.definition as {
                      event?: string
                      min_count?: number
                      unit?: string
                    }
                    const evaluation = evaluations[cohort.id]
                    return (
                      <TableRow key={cohort.id}>
                        <TableCell className="font-medium">{cohort.name}</TableCell>
                        <TableCell className="font-mono text-xs">{def.event}</TableCell>
                        <TableCell>v{cohort.version}</TableCell>
                        <TableCell>
                          {evaluation ? (
                            <div className="space-y-1 text-xs">
                              <div className="flex flex-wrap items-center gap-1">
                                <Badge>规模 {formatNumber(evaluation.data.size)}</Badge>
                                <Badge variant="outline">
                                  样本 {formatNumber(evaluation.sample_size)}
                                </Badge>
                                <WarningBadges warnings={evaluation.warnings} />
                              </div>
                              <p className="text-muted-foreground">
                                {formatDateTime(evaluation.as_of)} · {evaluation.data.deletion_note}
                              </p>
                            </div>
                          ) : (
                            '—'
                          )}
                        </TableCell>
                        <TableCell className="text-right">
                          <div className="flex justify-end gap-1">
                            <Button
                              size="sm"
                              variant="outline"
                              disabled={evaluate.isPending}
                              onClick={() => evaluate.mutate(cohort.id)}
                            >
                              评估
                            </Button>
                            <Button
                              size="sm"
                              variant="outline"
                              disabled={deleteCohort.isPending}
                              onClick={() => {
                                if (window.confirm(`删除分群「${cohort.name}」？`)) {
                                  deleteCohort.mutate(cohort.id)
                                }
                              }}
                            >
                              <Trash2 aria-hidden="true" />
                            </Button>
                          </div>
                        </TableCell>
                      </TableRow>
                    )
                  })}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  )
}
