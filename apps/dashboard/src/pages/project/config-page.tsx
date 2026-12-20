import { useEffect, useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, History, RefreshCw, Save, Send } from 'lucide-react'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest } from '@/lib/api'
import { formatDateTime, friendlyError } from '@/lib/format'
import type {
  ConfigDraft,
  ConfigSnapshot,
  ConfigVersion,
  DataResponse,
  ListResponse,
} from '@/lib/types'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { ErrorPanel, LoadingBlock, PageHeader } from '@/components/page'

export function ConfigPage() {
  const { project, env, app } = useProjectContext()
  const queryClient = useQueryClient()
  const [text, setText] = useState('')
  const [snapshot, setSnapshot] = useState<ConfigSnapshot | null>(null)
  const [actionError, setActionError] = useState<string | null>(null)
  const [actionMessage, setActionMessage] = useState<string | null>(null)

  const scope = { application_id: app?.id ?? '', environment_id: env.id }
  const draftQuery = useQuery({
    queryKey: [
      'project',
      project.id,
      'config',
      'draft',
      scope.application_id,
      scope.environment_id,
    ],
    queryFn: ({ signal }) =>
      apiRequest<DataResponse<ConfigDraft>>(`/projects/${project.id}/config`, {
        signal,
        query: scope,
      }),
    enabled: Boolean(app),
  })
  const historyQuery = useQuery({
    queryKey: [
      'project',
      project.id,
      'config',
      'history',
      scope.application_id,
      scope.environment_id,
    ],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<ConfigVersion>>(`/projects/${project.id}/config/history`, {
        signal,
        query: { ...scope, limit: 50 },
      }),
    enabled: Boolean(app),
  })

  useEffect(() => {
    const draft = draftQuery.data?.data
    if (draft) {
      setSnapshot(draft.snapshot)
      setText(JSON.stringify(draft.snapshot, null, 2))
    }
  }, [draftQuery.data])

  const saveDraft = useMutation({
    mutationFn: async () => {
      const parsed = JSON.parse(text) as ConfigSnapshot
      return apiRequest<DataResponse<ConfigDraft>>(`/projects/${project.id}/config`, {
        method: 'PUT',
        query: scope,
        headers: { 'If-Match': draftQuery.data?.data.etag ?? '' },
        body: { snapshot: parsed },
      })
    },
    onSuccess: async () => {
      setActionError(null)
      setActionMessage('草稿已保存为更高 revision')
      await queryClient.invalidateQueries({
        queryKey: [
          'project',
          project.id,
          'config',
          'draft',
          scope.application_id,
          scope.environment_id,
        ],
      })
    },
    onError: (error) => setActionError(friendlyError(error)),
  })

  const publish = useMutation({
    mutationFn: () =>
      apiRequest<DataResponse<ConfigVersion>>(`/projects/${project.id}/config/publish`, {
        method: 'POST',
        body: scope,
      }),
    onSuccess: async (res) => {
      setActionError(null)
      setActionMessage(`已发布 revision ${res.data.revision}`)
      await queryClient.invalidateQueries({
        queryKey: [
          'project',
          project.id,
          'config',
          'history',
          scope.application_id,
          scope.environment_id,
        ],
      })
    },
    onError: (error) => setActionError(friendlyError(error)),
  })

  const rollback = useMutation({
    mutationFn: (toRevision: number) =>
      apiRequest<DataResponse<ConfigVersion>>(`/projects/${project.id}/config/rollback`, {
        method: 'POST',
        body: { ...scope, to_revision: toRevision },
      }),
    onSuccess: async (res) => {
      setActionError(null)
      setActionMessage(
        `已从历史版本创建更高 revision ${res.data.revision}，不会改写历史或补造已丢弃事件`,
      )
      await queryClient.invalidateQueries({
        queryKey: [
          'project',
          project.id,
          'config',
          'history',
          scope.application_id,
          scope.environment_id,
        ],
      })
    },
    onError: (error) => setActionError(friendlyError(error)),
  })

  const draft = draftQuery.data?.data
  const history = historyQuery.data?.data ?? []
  const latestPublished = history[0]
  const diffLines = useMemo(() => {
    if (!snapshot || !latestPublished) return []
    const lines: string[] = []
    const prev = latestPublished.snapshot
    if (prev.enabled !== snapshot.enabled) {
      lines.push(`enabled: ${String(prev.enabled)} → ${String(snapshot.enabled)}`)
    }
    if (prev.ttl_seconds !== snapshot.ttl_seconds) {
      lines.push(`ttl_seconds: ${prev.ttl_seconds} → ${snapshot.ttl_seconds}`)
    }
    const names = new Set([...Object.keys(prev.events), ...Object.keys(snapshot.events)])
    for (const name of names) {
      const a = prev.events[name]
      const b = snapshot.events[name]
      if (!a && b) lines.push(`+ ${name}: ${b.enabled ? 'on' : 'off'} @ ${b.sample_rate}`)
      else if (a && !b) lines.push(`- ${name}`)
      else if (a && b && (a.enabled !== b.enabled || a.sample_rate !== b.sample_rate)) {
        lines.push(
          `${name}: ${a.enabled ? 'on' : 'off'}@${a.sample_rate} → ${b.enabled ? 'on' : 'off'}@${b.sample_rate}`,
        )
      }
    }
    return lines
  }, [snapshot, latestPublished])

  const submitSave = () => {
    try {
      JSON.parse(text)
      saveDraft.mutate()
    } catch {
      setActionError('配置 JSON 解析失败，请检查格式')
    }
  }

  const updateSnapshot = (updater: (draft: ConfigSnapshot) => ConfigSnapshot) => {
    setSnapshot((current) => {
      if (!current) return current
      const next = updater(current)
      setText(JSON.stringify(next, null, 2))
      return next
    })
  }

  if (!app) {
    return (
      <Card>
        <CardHeader>
          <CardTitle>尚无应用</CardTitle>
          <CardDescription>请先到接入页创建应用，才能发布该环境的配置。</CardDescription>
        </CardHeader>
      </Card>
    )
  }

  return (
    <div className="space-y-5">
      <PageHeader
        title="配置发布"
        description={`作用范围：${app.name} · ${env.name}。配置是完整允许列表，客户端以本地允许列表 ∩ 远程启用 ∩ 已发布定义求交；回滚创建更高 revision。`}
        actions={
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              void draftQuery.refetch()
              void historyQuery.refetch()
            }}
          >
            <RefreshCw aria-hidden="true" />
            刷新
          </Button>
        }
      />

      {actionError && (
        <Alert variant="destructive">
          <AlertTriangle aria-hidden="true" />
          <AlertTitle>操作失败</AlertTitle>
          <AlertDescription>{actionError}</AlertDescription>
        </Alert>
      )}
      {actionMessage && (
        <Alert>
          <AlertTitle>操作结果</AlertTitle>
          <AlertDescription>{actionMessage}</AlertDescription>
        </Alert>
      )}

      {draftQuery.isPending && <LoadingBlock rows={4} />}
      {draftQuery.isError && (
        <ErrorPanel error={draftQuery.error} onRetry={() => void draftQuery.refetch()} />
      )}
      {draft && snapshot && (
        <div className="space-y-4">
          <Card>
            <CardHeader>
              <div className="flex flex-wrap items-start justify-between gap-2">
                <div className="space-y-1">
                  <CardTitle>配置草稿</CardTitle>
                  <CardDescription>
                    当前草稿 revision {draft.revision} · ETag {draft.etag}
                    {latestPublished
                      ? ` · 已发布最新 revision ${latestPublished.revision}`
                      : ' · 尚未发布'}
                  </CardDescription>
                </div>
                <div className="flex flex-wrap gap-2">
                  <Button size="sm" onClick={submitSave} disabled={saveDraft.isPending}>
                    <Save aria-hidden="true" />
                    保存草稿
                  </Button>
                  <Button
                    size="sm"
                    variant="default"
                    disabled={publish.isPending || draft.revision === 0}
                    onClick={() => {
                      if (
                        env.slug === 'production' &&
                        !window.confirm(
                          '即将发布到生产环境，确认继续？发布后旧客户端按新配置生效。',
                        )
                      ) {
                        return
                      }
                      publish.mutate()
                    }}
                  >
                    <Send aria-hidden="true" />
                    {env.slug === 'production' ? '确认发布到生产' : '发布配置'}
                  </Button>
                </div>
              </div>
            </CardHeader>
            <CardContent className="space-y-4">
              <div className="grid gap-3 sm:grid-cols-4">
                <label className="flex items-center gap-2 text-sm">
                  <input
                    type="checkbox"
                    checked={snapshot.enabled}
                    onChange={(event) =>
                      updateSnapshot((current) => ({ ...current, enabled: event.target.checked }))
                    }
                  />
                  启用采集
                </label>
                <label className="space-y-1 text-xs">
                  <span className="text-muted-foreground">TTL 秒（300–86400）</span>
                  <input
                    type="number"
                    className="w-full rounded-md border bg-transparent px-2 py-1 text-sm"
                    value={snapshot.ttl_seconds}
                    onChange={(event) =>
                      updateSnapshot((current) => ({
                        ...current,
                        ttl_seconds: Number(event.target.value),
                      }))
                    }
                  />
                </label>
                <label className="space-y-1 text-xs">
                  <span className="text-muted-foreground">刷新间隔秒（5–300）</span>
                  <input
                    type="number"
                    className="w-full rounded-md border bg-transparent px-2 py-1 text-sm"
                    value={snapshot.flush_interval_seconds}
                    onChange={(event) =>
                      updateSnapshot((current) => ({
                        ...current,
                        flush_interval_seconds: Number(event.target.value),
                      }))
                    }
                  />
                </label>
                <label className="space-y-1 text-xs">
                  <span className="text-muted-foreground">批量大小（1–100）</span>
                  <input
                    type="number"
                    className="w-full rounded-md border bg-transparent px-2 py-1 text-sm"
                    value={snapshot.batch_size}
                    onChange={(event) =>
                      updateSnapshot((current) => ({
                        ...current,
                        batch_size: Number(event.target.value),
                      }))
                    }
                  />
                </label>
              </div>

              <div className="space-y-2">
                <p className="text-sm font-medium">事件允许列表（完整快照，未列出即禁用）</p>
                <div className="max-h-64 space-y-1 overflow-y-auto rounded-lg border p-2">
                  {Object.entries(snapshot.events).map(([name, config]) => (
                    <div
                      key={name}
                      className="flex flex-wrap items-center gap-3 rounded px-1 py-1 text-xs"
                    >
                      <span className="min-w-[220px] font-mono">{name}</span>
                      <label className="flex items-center gap-1">
                        <input
                          type="checkbox"
                          checked={config.enabled}
                          onChange={(event) =>
                            updateSnapshot((current) => ({
                              ...current,
                              events: {
                                ...current.events,
                                [name]: { ...config, enabled: event.target.checked },
                              },
                            }))
                          }
                        />
                        启用
                      </label>
                      <label className="flex items-center gap-1">
                        采样率
                        <input
                          type="number"
                          step="0.05"
                          min="0"
                          max="1"
                          className="w-20 rounded border bg-transparent px-1 py-0.5"
                          value={config.sample_rate}
                          onChange={(event) =>
                            updateSnapshot((current) => ({
                              ...current,
                              events: {
                                ...current.events,
                                [name]: { ...config, sample_rate: Number(event.target.value) },
                              },
                            }))
                          }
                        />
                      </label>
                    </div>
                  ))}
                </div>
              </div>

              <details className="rounded-lg border p-3 text-xs">
                <summary className="cursor-pointer font-medium">高级：直接编辑快照 JSON</summary>
                <textarea
                  aria-label="配置 JSON"
                  className="mt-2 min-h-56 w-full rounded-md border bg-transparent p-2 font-mono"
                  value={text}
                  onChange={(event) => {
                    setText(event.target.value)
                    try {
                      setSnapshot(JSON.parse(event.target.value) as ConfigSnapshot)
                    } catch {
                      // 保持文本编辑，保存时校验
                    }
                  }}
                />
              </details>

              {latestPublished && (
                <div className="space-y-1 rounded-lg border p-3 text-xs">
                  <p className="font-medium">
                    与最新已发布版本（revision {latestPublished.revision}）的差异预览
                  </p>
                  {diffLines.length === 0 ? (
                    <p className="text-muted-foreground">草稿与最新已发布版本一致。</p>
                  ) : (
                    <ul className="space-y-1 font-mono">
                      {diffLines.map((line) => (
                        <li key={line}>{line}</li>
                      ))}
                    </ul>
                  )}
                </div>
              )}
            </CardContent>
          </Card>
        </div>
      )}

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <History className="size-4" aria-hidden="true" />
            发布历史与回滚
          </CardTitle>
          <CardDescription>已发布版本不可变；回滚会创建更高 revision 的快照副本。</CardDescription>
        </CardHeader>
        <CardContent className="space-y-2">
          {historyQuery.isPending && <LoadingBlock rows={2} />}
          {historyQuery.isError && (
            <ErrorPanel error={historyQuery.error} onRetry={() => void historyQuery.refetch()} />
          )}
          {historyQuery.isSuccess && history.length === 0 && (
            <p className="text-sm text-muted-foreground">
              尚无已发布版本，客户端将使用构建期批准的最小集合。
            </p>
          )}
          {history.map((version, index) => (
            <div
              key={version.id}
              className="flex flex-wrap items-center justify-between gap-2 rounded-lg border p-3 text-xs"
            >
              <div className="space-y-1">
                <div className="flex items-center gap-2">
                  <Badge variant={index === 0 ? 'default' : 'outline'}>
                    revision {version.revision}
                  </Badge>
                  <span className="text-muted-foreground">
                    {formatDateTime(version.effective_at)} · digest{' '}
                    {version.schema_digest.slice(0, 10)}
                  </span>
                </div>
                <p className="text-muted-foreground">
                  启用事件{' '}
                  {Object.values(version.snapshot.events).filter((item) => item.enabled).length} 个
                  ·{version.snapshot.enabled ? ' 全局启用' : ' 全局关闭'}
                </p>
              </div>
              {index !== 0 && (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={rollback.isPending}
                  onClick={() => {
                    if (window.confirm(`从 revision ${version.revision} 创建新的回滚版本？`)) {
                      rollback.mutate(version.revision)
                    }
                  }}
                >
                  回滚到此版本
                </Button>
              )}
            </div>
          ))}
        </CardContent>
      </Card>
    </div>
  )
}
