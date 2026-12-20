import { useMemo, useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronDown, ChevronRight } from 'lucide-react'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest } from '@/lib/api'
import { formatDateTime, friendlyError, isoDaysAgo } from '@/lib/format'
import type { DataResponse, EventDefinition, ListResponse, OverviewResponse } from '@/lib/types'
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
import { ErrorPanel, LoadingBlock, PageHeader } from '@/components/page'

function latestByName(definitions: EventDefinition[]): EventDefinition[] {
  const map = new Map<string, EventDefinition>()
  for (const def of definitions) {
    const prev = map.get(def.event_name)
    if (!prev || def.event_version > prev.event_version) map.set(def.event_name, def)
  }
  return [...map.values()].sort((a, b) => a.event_name.localeCompare(b.event_name))
}

export function EventsPage() {
  const { project, env, app } = useProjectContext()
  const queryClient = useQueryClient()
  const [query, setQuery] = useState('')
  const [expanded, setExpanded] = useState<string | null>(null)
  const [showCreate, setShowCreate] = useState(false)

  const definitionsQuery = useQuery({
    queryKey: ['project', project.id, 'definitions'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<EventDefinition>>(`/projects/${project.id}/definitions`, { signal }),
  })
  const window = useMemo(() => isoDaysAgo(7), [])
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

  const toggleStatus = useMutation({
    mutationFn: ({ def, status }: { def: EventDefinition; status: 'published' | 'disabled' }) =>
      apiRequest<DataResponse<EventDefinition>>(
        `/projects/${project.id}/definitions/${encodeURIComponent(def.event_name)}/versions/${def.event_version}`,
        { method: 'PATCH', body: { status } },
      ),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'definitions'] })
    },
  })

  const [newName, setNewName] = useState('')
  const [newVersion, setNewVersion] = useState('1')
  const [newType, setNewType] = useState('track')
  const [newDescription, setNewDescription] = useState('')
  const [newTrigger, setNewTrigger] = useState('')
  const [newProperties, setNewProperties] = useState('{}')
  const [newRequired, setNewRequired] = useState('')
  const [newSources, setNewSources] = useState<'client' | 'server' | 'both'>('client')
  const [createError, setCreateError] = useState<string | null>(null)

  const createDefinition = useMutation({
    mutationFn: async () => {
      const properties = JSON.parse(newProperties) as Record<string, unknown>
      return apiRequest<DataResponse<EventDefinition>>(`/projects/${project.id}/definitions`, {
        method: 'POST',
        body: {
          event_name: newName,
          event_version: Number(newVersion),
          event_type: newType,
          description: newDescription,
          trigger_note: newTrigger,
          sources: newSources === 'both' ? ['client', 'server'] : [newSources],
          required_properties: newRequired
            .split(',')
            .map((item) => item.trim())
            .filter(Boolean),
          properties,
        },
      })
    },
    onSuccess: async () => {
      setCreateError(null)
      setShowCreate(false)
      setNewName('')
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'definitions'] })
    },
    onError: (error) => setCreateError(friendlyError(error)),
  })

  const submitDefinition = (event: FormEvent) => {
    event.preventDefault()
    try {
      JSON.parse(newProperties)
      setCreateError(null)
    } catch {
      setCreateError('properties 必须是合法 JSON 对象')
      return
    }
    createDefinition.mutate()
  }

  const definitions = definitionsQuery.data?.data ?? []
  const latest = useMemo(() => latestByName(definitions), [definitions])
  const filtered = latest.filter((def) => {
    const q = query.trim().toLowerCase()
    if (!q) return true
    return (
      def.event_name.toLowerCase().includes(q) ||
      def.description.toLowerCase().includes(q) ||
      def.event_type.toLowerCase().includes(q)
    )
  })
  const featureMap = new Map(
    (overviewQuery.data?.data.features ?? []).map((feature) => [feature.event, feature]),
  )

  return (
    <div className="space-y-5">
      <PageHeader
        title="事件字典"
        description="展示名称、版本、归属、来源、触发时机、必填条件、枚举、启停与窗口内计数。历史版本保留不原地改写；修复通过禁用受影响定义或发布新版本。"
        actions={
          <Button variant="outline" size="sm" onClick={() => setShowCreate((v) => !v)}>
            {showCreate ? '收起' : '新增定义版本'}
          </Button>
        }
      />

      {showCreate && (
        <Card>
          <CardHeader>
            <CardTitle>新增事件定义版本</CardTitle>
            <CardDescription>
              必须使用高于现有版本的版本号；枚举必须在 v1 目录中登记。
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form className="space-y-3" onSubmit={submitDefinition}>
              <div className="grid gap-2 sm:grid-cols-4">
                <Input
                  aria-label="事件名"
                  placeholder="event_name"
                  value={newName}
                  onChange={(event) => setNewName(event.target.value)}
                />
                <Input
                  aria-label="事件版本"
                  type="number"
                  min={1}
                  value={newVersion}
                  onChange={(event) => setNewVersion(event.target.value)}
                />
                <Select value={newType} onValueChange={setNewType}>
                  <SelectTrigger aria-label="事件类型">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {['track', 'lifecycle', 'page', 'exposure', 'performance', 'error'].map(
                      (item) => (
                        <SelectItem key={item} value={item}>
                          {item}
                        </SelectItem>
                      ),
                    )}
                  </SelectContent>
                </Select>
                <Select
                  value={newSources}
                  onValueChange={(v) => setNewSources(v as typeof newSources)}
                >
                  <SelectTrigger aria-label="来源">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="client">client</SelectItem>
                    <SelectItem value="server">server</SelectItem>
                    <SelectItem value="both">client + server</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div className="grid gap-2 sm:grid-cols-2">
                <Input
                  aria-label="说明"
                  placeholder="说明"
                  value={newDescription}
                  onChange={(event) => setNewDescription(event.target.value)}
                />
                <Input
                  aria-label="触发时机"
                  placeholder="触发时机"
                  value={newTrigger}
                  onChange={(event) => setNewTrigger(event.target.value)}
                />
              </div>
              <Input
                aria-label="必填属性"
                placeholder="必填属性，逗号分隔"
                value={newRequired}
                onChange={(event) => setNewRequired(event.target.value)}
              />
              <textarea
                aria-label="属性 JSON"
                className="min-h-28 w-full rounded-md border bg-transparent p-2 font-mono text-xs"
                value={newProperties}
                onChange={(event) => setNewProperties(event.target.value)}
              />
              {createError && (
                <Alert variant="destructive">
                  <AlertTitle>创建失败</AlertTitle>
                  <AlertDescription>{createError}</AlertDescription>
                </Alert>
              )}
              <Button type="submit" size="sm" disabled={createDefinition.isPending || !newName}>
                发布定义
              </Button>
            </form>
          </CardContent>
        </Card>
      )}

      <Card>
        <CardHeader>
          <CardTitle>已登记定义（最新版本）</CardTitle>
          <CardDescription>
            共 {latest.length} 个事件，显示窗口内计数来自最近 7 天概览。
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <Input
            aria-label="搜索事件"
            placeholder="搜索事件名、说明或类型"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            className="max-w-sm"
          />
          {definitionsQuery.isPending && <LoadingBlock />}
          {definitionsQuery.isError && (
            <ErrorPanel
              error={definitionsQuery.error}
              onRetry={() => void definitionsQuery.refetch()}
            />
          )}
          {definitionsQuery.isSuccess && (
            <div className="overflow-x-auto rounded-lg border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead className="w-8" />
                    <TableHead>事件</TableHead>
                    <TableHead>类型</TableHead>
                    <TableHead>版本</TableHead>
                    <TableHead>来源</TableHead>
                    <TableHead>触发/说明</TableHead>
                    <TableHead>窗口计数</TableHead>
                    <TableHead>状态</TableHead>
                    <TableHead>操作</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {filtered.map((def) => {
                    const key = `${def.event_name}@${def.event_version}`
                    const isOpen = expanded === key
                    const feature = featureMap.get(def.event_name)
                    return (
                      <DefinitionRows
                        key={key}
                        def={def}
                        isOpen={isOpen}
                        feature={feature}
                        onToggle={() => setExpanded(isOpen ? null : key)}
                        onStatus={(status) => toggleStatus.mutate({ def, status })}
                        busy={toggleStatus.isPending}
                        error={toggleStatus.isError ? friendlyError(toggleStatus.error) : null}
                      />
                    )
                  })}
                </TableBody>
              </Table>
              {filtered.length === 0 && (
                <p className="p-4 text-sm text-muted-foreground">没有匹配的事件定义。</p>
              )}
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  )
}

function DefinitionRows({
  def,
  isOpen,
  feature,
  onToggle,
  onStatus,
  busy,
  error,
}: {
  def: EventDefinition
  isOpen: boolean
  feature?: { count: number; installations: number; success: number; failed: number }
  onToggle: () => void
  onStatus: (status: 'published' | 'disabled') => void
  busy: boolean
  error: string | null
}) {
  return (
    <>
      <TableRow>
        <TableCell>
          <Button
            variant="ghost"
            size="icon"
            aria-label={isOpen ? '收起详情' : '展开详情'}
            onClick={onToggle}
          >
            {isOpen ? <ChevronDown aria-hidden="true" /> : <ChevronRight aria-hidden="true" />}
          </Button>
        </TableCell>
        <TableCell className="font-mono text-xs">{def.event_name}</TableCell>
        <TableCell>
          <Badge variant="outline">{def.event_type}</Badge>
        </TableCell>
        <TableCell>v{def.event_version}</TableCell>
        <TableCell>{def.sources.join(', ')}</TableCell>
        <TableCell className="max-w-xs truncate text-xs text-muted-foreground">
          {def.trigger_note || def.description || '—'}
        </TableCell>
        <TableCell className="tabular-nums">
          {feature
            ? `${feature.count}（成功 ${feature.success} / 失败 ${feature.failed}）`
            : '0 或待接入'}
        </TableCell>
        <TableCell>
          <Badge variant={def.status === 'published' ? 'default' : 'secondary'}>{def.status}</Badge>
        </TableCell>
        <TableCell>
          <Button
            size="sm"
            variant="outline"
            disabled={busy}
            onClick={() => onStatus(def.status === 'published' ? 'disabled' : 'published')}
          >
            {def.status === 'published' ? '禁用' : '启用'}
          </Button>
        </TableCell>
      </TableRow>
      {isOpen && (
        <TableRow>
          <TableCell colSpan={9} className="bg-muted/30">
            <div className="grid gap-4 p-2 text-xs lg:grid-cols-2">
              <div className="space-y-2">
                <p>
                  <span className="text-muted-foreground">说明：</span>
                  {def.description || '—'}
                </p>
                <p>
                  <span className="text-muted-foreground">触发时机：</span>
                  {def.trigger_note || '—'}
                </p>
                <p>
                  <span className="text-muted-foreground">必填属性：</span>
                  {def.required_properties.length ? def.required_properties.join(', ') : '无'}
                </p>
                <p>
                  <span className="text-muted-foreground">最近发布：</span>
                  {formatDateTime(def.published_at)}
                </p>
                {error && <p className="text-destructive">{error}</p>}
              </div>
              <div className="space-y-2">
                <p className="font-medium">属性定义</p>
                <div className="overflow-x-auto rounded border bg-background">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>属性</TableHead>
                        <TableHead>类型</TableHead>
                        <TableHead>约束</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {Object.entries(def.properties).map(([name, prop]) => (
                        <TableRow key={name}>
                          <TableCell className="font-mono">{name}</TableCell>
                          <TableCell>{prop.type}</TableCell>
                          <TableCell className="font-mono text-[11px]">
                            {[
                              prop.enum_ref ? `enum=${prop.enum_ref}` : '',
                              prop.min !== undefined ? `min=${prop.min}` : '',
                              prop.max !== undefined ? `max=${prop.max}` : '',
                              prop.max_length ? `max_length=${prop.max_length}` : '',
                            ]
                              .filter(Boolean)
                              .join(' ') || '—'}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </div>
                {def.required_when.length > 0 && (
                  <p className="text-muted-foreground">
                    条件必填：
                    {def.required_when
                      .map(
                        (rule) =>
                          `${rule.when.property}=${String(rule.when.equals)} → ${rule.required.join(',')}`,
                      )
                      .join('；')}
                  </p>
                )}
              </div>
            </div>
          </TableCell>
        </TableRow>
      )}
    </>
  )
}
