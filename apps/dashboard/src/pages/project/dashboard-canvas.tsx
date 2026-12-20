import { useEffect, useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, GripVertical, Save, Trash2 } from 'lucide-react'
import { Link } from 'react-router'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest } from '@/lib/api'
import { friendlyError } from '@/lib/format'
import type {
  Dashboard,
  DashboardWidget,
  DataResponse,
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

const SIZE_CLASS: Record<DashboardWidget['size'], string> = {
  small: 'sm:col-span-1',
  medium: 'sm:col-span-2',
  large: 'sm:col-span-3',
  full: 'sm:col-span-4',
}

export function DashboardCanvas() {
  const { project } = useProjectContext()
  const queryClient = useQueryClient()
  const [selectedId, setSelectedId] = useState('')
  const [dashName, setDashName] = useState('')
  const [dashTemplate, setDashTemplate] = useState('general')
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)

  const dashboardsQuery = useQuery({
    queryKey: ['project', project.id, 'dashboards'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<Dashboard>>(`/projects/${project.id}/dashboards`, { signal }),
  })
  const insightsQuery = useQuery({
    queryKey: ['project', project.id, 'insights'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<SavedInsight>>(`/projects/${project.id}/insights`, { signal }),
  })
  const dashboards = dashboardsQuery.data?.data ?? []
  const insights = insightsQuery.data?.data ?? []
  useEffect(() => {
    if (!selectedId && dashboards.length > 0) setSelectedId(dashboards[0].id)
  }, [dashboards, selectedId])

  const widgetsQuery = useQuery({
    queryKey: ['project', project.id, 'dashboards', selectedId, 'widgets'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<DashboardWidget>>(
        `/projects/${project.id}/dashboards/${selectedId}/widgets`,
        {
          signal,
        },
      ),
    enabled: Boolean(selectedId),
  })
  const [widgets, setWidgets] = useState<DashboardWidget[]>([])
  useEffect(() => {
    if (widgetsQuery.data?.data) setWidgets(widgetsQuery.data.data)
  }, [widgetsQuery.data])

  const createDashboard = useMutation({
    mutationFn: () =>
      apiRequest<DataResponse<Dashboard>>(`/projects/${project.id}/dashboards`, {
        method: 'POST',
        body: { name: dashName, template: dashTemplate, config: {} },
      }),
    onSuccess: async (res) => {
      setDashName('')
      setSelectedId(res.data.id)
      setError(null)
      setNotice(`看板「${res.data.name}」已创建，可添加保存分析组件并拖拽排序`)
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'dashboards'] })
    },
    onError: (err) => setError(friendlyError(err)),
  })

  const [insightId, setInsightId] = useState('')
  const [widgetTitle, setWidgetTitle] = useState('')
  const [widgetSize, setWidgetSize] = useState<DashboardWidget['size']>('medium')
  const addWidget = useMutation({
    mutationFn: () =>
      apiRequest<DataResponse<DashboardWidget>>(
        `/projects/${project.id}/dashboards/${selectedId}/widgets`,
        {
          method: 'POST',
          body: {
            insight_id: insightId || undefined,
            kind: insightId ? 'insight' : 'text',
            title: widgetTitle || '未命名组件',
            size: widgetSize,
            position: widgets.length,
            config: {},
          },
        },
      ),
    onSuccess: async () => {
      setWidgetTitle('')
      setError(null)
      await queryClient.invalidateQueries({
        queryKey: ['project', project.id, 'dashboards', selectedId, 'widgets'],
      })
    },
    onError: (err) => setError(friendlyError(err)),
  })

  const saveLayout = useMutation({
    mutationFn: () =>
      apiRequest<ListResponse<DashboardWidget>>(
        `/projects/${project.id}/dashboards/${selectedId}/layout`,
        {
          method: 'PATCH',
          body: {
            widgets: widgets.map((widget, index) => ({
              id: widget.id,
              position: index,
              size: widget.size,
            })),
          },
        },
      ),
    onSuccess: async () => {
      setError(null)
      setNotice('布局已保存（服务端重新校验组件归属与位置）')
      await queryClient.invalidateQueries({
        queryKey: ['project', project.id, 'dashboards', selectedId, 'widgets'],
      })
    },
    onError: (err) => setError(friendlyError(err)),
  })

  const deleteWidget = useMutation({
    mutationFn: (widgetId: string) =>
      apiRequest<void>(`/projects/${project.id}/dashboards/${selectedId}/widgets/${widgetId}`, {
        method: 'DELETE',
      }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({
        queryKey: ['project', project.id, 'dashboards', selectedId, 'widgets'],
      })
    },
    onError: (err) => setError(friendlyError(err)),
  })

  const [dragId, setDragId] = useState<string | null>(null)

  const moveWidget = (fromIndex: number, toIndex: number) => {
    if (toIndex < 0 || toIndex >= widgets.length || fromIndex === toIndex) return
    setWidgets((prev) => {
      const next = [...prev]
      const [moved] = next.splice(fromIndex, 1)
      next.splice(toIndex, 0, moved)
      return next
    })
  }

  const changeSize = (widgetId: string, size: DashboardWidget['size']) => {
    setWidgets((prev) => prev.map((w) => (w.id === widgetId ? { ...w, size } : w)))
  }

  const insightMap = new Map(insights.map((insight) => [insight.id, insight]))

  const submitDashboard = (e: FormEvent) => {
    e.preventDefault()
    if (dashName.trim()) createDashboard.mutate()
  }
  const submitWidget = (e: FormEvent) => {
    e.preventDefault()
    if (selectedId) addWidget.mutate()
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>可复用拖拽看板</CardTitle>
        <CardDescription>
          支持组件拖拽、键盘排序/调整尺寸与表格替代视图；组件引用保存分析版本，删除分析或权限不足时显式显示待接入。
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {error && (
          <Alert variant="destructive">
            <AlertTitle>看板操作失败</AlertTitle>
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        )}
        {notice && (
          <Alert>
            <AlertTitle>看板提示</AlertTitle>
            <AlertDescription>{notice}</AlertDescription>
          </Alert>
        )}
        <div className="grid gap-3 md:grid-cols-2">
          <form className="flex flex-wrap items-end gap-2" onSubmit={submitDashboard}>
            <Input
              aria-label="新看板名称"
              placeholder="新看板名称"
              value={dashName}
              onChange={(e) => setDashName(e.target.value)}
              className="max-w-[200px]"
            />
            <Select value={dashTemplate} onValueChange={setDashTemplate}>
              <SelectTrigger aria-label="看板模板" className="w-[150px]">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="general">general</SelectItem>
                <SelectItem value="utility">utility</SelectItem>
                <SelectItem value="community">community</SelectItem>
              </SelectContent>
            </Select>
            <Button
              type="submit"
              size="sm"
              disabled={createDashboard.isPending || !dashName.trim()}
            >
              创建看板
            </Button>
          </form>
          <div className="flex flex-wrap items-center gap-2">
            <Select value={selectedId} onValueChange={setSelectedId}>
              <SelectTrigger aria-label="选择看板" className="w-[240px]">
                <SelectValue placeholder="选择看板" />
              </SelectTrigger>
              <SelectContent>
                {dashboards.map((dash) => (
                  <SelectItem key={dash.id} value={dash.id}>
                    {dash.name}
                    {dash.template ? ` · ${dash.template}` : ''}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Button
              variant="outline"
              size="sm"
              disabled={!selectedId || saveLayout.isPending}
              onClick={() => saveLayout.mutate()}
            >
              <Save aria-hidden="true" />
              保存布局
            </Button>
          </div>
        </div>

        {selectedId && (
          <>
            <form
              className="flex flex-wrap items-end gap-2 rounded-lg border p-3"
              onSubmit={submitWidget}
            >
              <Select value={insightId} onValueChange={setInsightId}>
                <SelectTrigger aria-label="选择保存分析" className="w-[260px]">
                  <SelectValue placeholder="选择保存分析（可选）" />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="">无（文本/占位组件）</SelectItem>
                  {insights.map((insight) => (
                    <SelectItem key={insight.id} value={insight.id}>
                      {insight.name}（{insight.kind}）
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Input
                aria-label="组件标题"
                placeholder="组件标题"
                value={widgetTitle}
                onChange={(e) => setWidgetTitle(e.target.value)}
                className="max-w-[180px]"
              />
              <Select
                value={widgetSize}
                onValueChange={(v) => setWidgetSize(v as DashboardWidget['size'])}
              >
                <SelectTrigger aria-label="组件尺寸" className="w-[120px]">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="small">小</SelectItem>
                  <SelectItem value="medium">中</SelectItem>
                  <SelectItem value="large">大</SelectItem>
                  <SelectItem value="full">整行</SelectItem>
                </SelectContent>
              </Select>
              <Button type="submit" size="sm" disabled={addWidget.isPending}>
                添加组件
              </Button>
            </form>

            {widgetsQuery.isPending && <p className="text-sm text-muted-foreground">加载组件中…</p>}
            {widgets.length === 0 ? (
              <p className="text-sm text-muted-foreground">
                当前看板暂无组件，请添加保存分析或文本组件。
              </p>
            ) : (
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-4">
                {widgets.map((widget, index) => {
                  const insight = widget.insight_id ? insightMap.get(widget.insight_id) : undefined
                  return (
                    <div
                      key={widget.id}
                      draggable
                      onDragStart={() => setDragId(widget.id)}
                      onDragEnd={() => setDragId(null)}
                      onDragOver={(e) => e.preventDefault()}
                      onDrop={() => {
                        if (!dragId) return
                        const from = widgets.findIndex((w) => w.id === dragId)
                        moveWidget(from, index)
                        setDragId(null)
                      }}
                      className={`rounded-lg border bg-background p-3 ${SIZE_CLASS[widget.size] ?? 'sm:col-span-2'} ${
                        dragId === widget.id ? 'opacity-50' : ''
                      }`}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <div className="space-y-1">
                          <div className="flex flex-wrap items-center gap-1">
                            <GripVertical
                              className="size-4 text-muted-foreground"
                              aria-hidden="true"
                            />
                            <span className="text-sm font-medium">
                              {widget.title || '未命名组件'}
                            </span>
                            <Badge variant="outline">{widget.kind}</Badge>
                            <Badge variant="outline">#{index + 1}</Badge>
                          </div>
                          {insight ? (
                            <p className="text-xs text-muted-foreground">
                              {insight.name} · v{insight.version} / query v{insight.query_version}
                            </p>
                          ) : widget.insight_id ? (
                            <p className="text-xs text-destructive">
                              引用的保存分析已删除或无权访问（待接入）
                            </p>
                          ) : (
                            <p className="text-xs text-muted-foreground">静态文本/占位组件</p>
                          )}
                          {insight && (
                            <Link
                              to={`/p/${project.id}/${
                                insight.kind === 'funnel'
                                  ? 'funnels'
                                  : insight.kind === 'retention'
                                    ? 'retention'
                                    : 'insights'
                              }`}
                              className="text-xs underline underline-offset-2"
                            >
                              打开分析配置
                            </Link>
                          )}
                        </div>
                        <div className="flex flex-col gap-1">
                          <Select
                            value={widget.size}
                            onValueChange={(v) =>
                              changeSize(widget.id, v as DashboardWidget['size'])
                            }
                          >
                            <SelectTrigger
                              aria-label="调整组件尺寸"
                              className="h-7 w-[88px] text-xs"
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              <SelectItem value="small">小</SelectItem>
                              <SelectItem value="medium">中</SelectItem>
                              <SelectItem value="large">大</SelectItem>
                              <SelectItem value="full">整行</SelectItem>
                            </SelectContent>
                          </Select>
                          <div className="flex justify-end gap-1">
                            <Button
                              size="icon-sm"
                              variant="ghost"
                              aria-label={`上移 ${widget.title}`}
                              disabled={index === 0}
                              onClick={() => moveWidget(index, index - 1)}
                            >
                              <ArrowUp aria-hidden="true" />
                            </Button>
                            <Button
                              size="icon-sm"
                              variant="ghost"
                              aria-label={`下移 ${widget.title}`}
                              disabled={index === widgets.length - 1}
                              onClick={() => moveWidget(index, index + 1)}
                            >
                              <ArrowDown aria-hidden="true" />
                            </Button>
                            <Button
                              size="icon-sm"
                              variant="ghost"
                              aria-label={`删除 ${widget.title}`}
                              disabled={deleteWidget.isPending}
                              onClick={() => {
                                if (window.confirm(`删除组件「${widget.title}」？`)) {
                                  deleteWidget.mutate(widget.id)
                                }
                              }}
                            >
                              <Trash2 aria-hidden="true" />
                            </Button>
                          </div>
                        </div>
                      </div>
                    </div>
                  )
                })}
              </div>
            )}

            {widgets.length > 0 && (
              <details className="rounded-lg border p-3 text-xs">
                <summary className="cursor-pointer font-medium">
                  表格替代视图（键盘/读屏可用）
                </summary>
                <div className="mt-2 overflow-x-auto">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>顺序</TableHead>
                        <TableHead>标题</TableHead>
                        <TableHead>类型</TableHead>
                        <TableHead>尺寸</TableHead>
                        <TableHead>保存分析</TableHead>
                        <TableHead>排序</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {widgets.map((widget, index) => (
                        <TableRow key={widget.id}>
                          <TableCell>{index + 1}</TableCell>
                          <TableCell>{widget.title}</TableCell>
                          <TableCell>{widget.kind}</TableCell>
                          <TableCell>{widget.size}</TableCell>
                          <TableCell className="font-mono text-[11px]">
                            {widget.insight_id
                              ? (insightMap.get(widget.insight_id)?.name ?? '待接入')
                              : '—'}
                          </TableCell>
                          <TableCell>
                            <div className="flex gap-1">
                              <Button
                                size="sm"
                                variant="outline"
                                disabled={index === 0}
                                onClick={() => moveWidget(index, index - 1)}
                              >
                                上移
                              </Button>
                              <Button
                                size="sm"
                                variant="outline"
                                disabled={index === widgets.length - 1}
                                onClick={() => moveWidget(index, index + 1)}
                              >
                                下移
                              </Button>
                            </div>
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </div>
              </details>
            )}
          </>
        )}
      </CardContent>
    </Card>
  )
}
