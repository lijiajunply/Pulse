import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, RefreshCw, Trash2 } from 'lucide-react'
import { useProjectContext } from '@/app/project-layout'
import { DashboardCanvas } from '@/pages/project/dashboard-canvas'
import { apiRequest } from '@/lib/api'
import { formatDateTime, friendlyError } from '@/lib/format'
import type { ExportJob, ListResponse, SavedInsight } from '@/lib/types'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { ErrorPanel, LoadingBlock, PageHeader } from '@/components/page'

const TEMPLATES = [
  {
    id: 'general',
    name: '通用模板',
    description: '活跃、新增、事件、性能与质量概览，适用于任意产品。',
  },
  {
    id: 'utility',
    name: '工具模板（光序）',
    description: '课表可用、登录、课程导入、提醒、付款码与功能入口。',
  },
  {
    id: 'community',
    name: '社区模板（MarketOurs）',
    description: '详情浏览、编辑发布、互动、曝光与可信发帖。',
  },
]

export function DashboardsPage() {
  const { project } = useProjectContext()
  const queryClient = useQueryClient()
  const insightsQuery = useQuery({
    queryKey: ['project', project.id, 'insights'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<SavedInsight>>(`/projects/${project.id}/insights`, { signal }),
  })
  const exportsQuery = useQuery({
    queryKey: ['project', project.id, 'exports'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<ExportJob>>(`/projects/${project.id}/exports`, { signal }),
  })
  const [tokens, setTokens] = useState<Record<string, string>>({})
  const [notice, setNotice] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)

  const createExport = useMutation({
    mutationFn: (insightId: string) =>
      apiRequest<{ data: { id: string; download_token: string; status: string } }>(
        `/projects/${project.id}/exports`,
        { method: 'POST', body: { insight_id: insightId } },
      ),
    onSuccess: (res) => {
      setTokens((prev) => ({ ...prev, [res.data.id]: res.data.download_token }))
      setNotice(`导出任务 ${res.data.id} 已创建（${res.data.status}）；凭证仅本次显示`)
      setError(null)
      void queryClient.invalidateQueries({ queryKey: ['project', project.id, 'exports'] })
    },
    onError: (err) => setError(friendlyError(err)),
  })
  const revokeExport = useMutation({
    mutationFn: (id: string) =>
      apiRequest<unknown>(`/projects/${project.id}/exports/${id}/revoke`, { method: 'POST' }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'exports'] })
    },
    onError: (err) => setError(friendlyError(err)),
  })
  const deleteInsight = useMutation({
    mutationFn: (id: string) =>
      apiRequest<void>(`/projects/${project.id}/insights/${id}`, { method: 'DELETE' }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'insights'] })
    },
  })

  const downloadExport = async (job: ExportJob) => {
    const token = tokens[job.id]
    if (!token) {
      setError('短时导出凭证只在创建响应中展示一次，请重新申请导出')
      return
    }
    try {
      const apiBase = (import.meta.env.VITE_API_BASE_URL || '/api/v1').replace(/\/$/, '')
      const response = await fetch(
        `${apiBase}/projects/${project.id}/exports/${job.id}/download?format=csv`,
        {
          credentials: 'include',
          headers: { 'X-Pulse-Export-Token': token, Accept: 'text/csv' },
        },
      )
      if (!response.ok) {
        setError(`下载失败：HTTP ${response.status}`)
        return
      }
      const blob = await response.blob()
      const url = URL.createObjectURL(blob)
      const link = document.createElement('a')
      link.href = url
      link.download = `${job.filename?.replace(/\.json$/, '.csv') || 'pulse-export.csv'}`
      link.click()
      URL.revokeObjectURL(url)
    } catch (err) {
      setError(friendlyError(err))
    }
  }

  const insights = insightsQuery.data?.data ?? []
  const exports = exportsQuery.data?.data ?? []

  return (
    <div className="space-y-5">
      <PageHeader
        title="看板与导出"
        description={`当前项目模板 ${project.template} · 固定模板快照与保存分析引用定义版本；聚合导出仅限单项目、短时可撤销下载，生产默认禁止原始导出。`}
        actions={
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              void insightsQuery.refetch()
              void exportsQuery.refetch()
            }}
          >
            <RefreshCw aria-hidden="true" />
            刷新
          </Button>
        }
      />

      {error && (
        <Alert variant="destructive">
          <AlertTitle>操作失败</AlertTitle>
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      )}
      {notice && (
        <Alert>
          <AlertTitle>导出提示</AlertTitle>
          <AlertDescription>{notice}</AlertDescription>
        </Alert>
      )}

      <DashboardCanvas />

      <div className="grid gap-3 md:grid-cols-3">
        {TEMPLATES.map((template) => (
          <Card
            key={template.id}
            className={template.id === project.template ? 'ring-2 ring-primary' : ''}
          >
            <CardHeader>
              <CardTitle className="flex items-center gap-2">
                {template.name}
                {template.id === project.template && <Badge>当前项目</Badge>}
              </CardTitle>
              <CardDescription>{template.description}</CardDescription>
            </CardHeader>
            <CardContent>
              <p className="text-xs text-muted-foreground">
                模板快照版本化保存在 `templates/{template.id}
                /template.json`；缺失事件显示待接入，不伪装为 0。
              </p>
            </CardContent>
          </Card>
        ))}
      </div>

      <Card>
        <CardHeader>
          <CardTitle>保存的分析</CardTitle>
          <CardDescription>
            可基于保存分析申请聚合导出；导出任务由 Worker 生成，下载前再次鉴权。
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-2">
          {insightsQuery.isPending && <LoadingBlock rows={2} />}
          {insightsQuery.isError && <ErrorPanel error={insightsQuery.error} />}
          {insightsQuery.isSuccess && insights.length === 0 && (
            <p className="text-sm text-muted-foreground">
              尚无保存分析，请先在趋势/漏斗/留存页保存。
            </p>
          )}
          {insights.map((insight) => (
            <div
              key={insight.id}
              className="flex flex-wrap items-center justify-between gap-2 rounded-lg border p-3 text-xs"
            >
              <div className="space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium">{insight.name}</span>
                  <Badge variant="outline">{insight.kind}</Badge>
                  <Badge variant="outline">
                    v{insight.version} / query v{insight.query_version}
                  </Badge>
                </div>
                <p className="text-muted-foreground">更新于 {formatDateTime(insight.updated_at)}</p>
              </div>
              <div className="flex flex-wrap gap-1">
                {(insight.kind === 'trend' ||
                  insight.kind === 'breakdown' ||
                  insight.kind === 'funnel' ||
                  insight.kind === 'retention') && (
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={createExport.isPending}
                    onClick={() => createExport.mutate(insight.id)}
                  >
                    <Download aria-hidden="true" />
                    申请聚合导出
                  </Button>
                )}
                <Button
                  size="sm"
                  variant="outline"
                  disabled={deleteInsight.isPending}
                  onClick={() => {
                    if (window.confirm(`删除保存分析「${insight.name}」？`))
                      deleteInsight.mutate(insight.id)
                  }}
                >
                  <Trash2 aria-hidden="true" />
                  删除
                </Button>
              </div>
            </div>
          ))}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>导出任务</CardTitle>
          <CardDescription>
            仅单项目聚合导出；短时（15
            分钟）可撤销下载；权限撤销后旧凭证不可用；不提供原始事件导出。
          </CardDescription>
        </CardHeader>
        <CardContent>
          {exportsQuery.isPending && <LoadingBlock rows={2} />}
          {exportsQuery.isError && <ErrorPanel error={exportsQuery.error} />}
          {exportsQuery.isSuccess && exports.length === 0 && (
            <p className="text-sm text-muted-foreground">尚无导出任务。</p>
          )}
          {exports.length > 0 && (
            <div className="overflow-x-auto rounded-lg border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>任务</TableHead>
                    <TableHead>类型</TableHead>
                    <TableHead>状态</TableHead>
                    <TableHead>行数</TableHead>
                    <TableHead>过期时间</TableHead>
                    <TableHead />
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {exports.map((job) => (
                    <TableRow key={job.id}>
                      <TableCell className="font-mono text-xs">{job.id.slice(0, 8)}</TableCell>
                      <TableCell>{job.kind}</TableCell>
                      <TableCell>
                        <Badge variant={job.status === 'ready' ? 'default' : 'outline'}>
                          {job.status}
                        </Badge>
                      </TableCell>
                      <TableCell className="tabular-nums">{job.row_count ?? 0}</TableCell>
                      <TableCell>{formatDateTime(job.expires_at)}</TableCell>
                      <TableCell className="text-right">
                        <div className="flex justify-end gap-1">
                          {job.status === 'ready' && (
                            <Button
                              size="sm"
                              variant="outline"
                              onClick={() => void downloadExport(job)}
                            >
                              下载 CSV
                            </Button>
                          )}
                          {job.status !== 'revoked' && job.status !== 'expired' && (
                            <Button
                              size="sm"
                              variant="outline"
                              disabled={revokeExport.isPending}
                              onClick={() => {
                                if (window.confirm('撤销后该导出不可再下载，确认继续？')) {
                                  revokeExport.mutate(job.id)
                                }
                              }}
                            >
                              撤销
                            </Button>
                          )}
                        </div>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  )
}
