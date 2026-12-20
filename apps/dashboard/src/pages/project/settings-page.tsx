import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { KeyRound, ShieldAlert, Trash2, UserPlus } from 'lucide-react'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest } from '@/lib/api'
import { formatDateTime, friendlyError } from '@/lib/format'
import type {
  ApiKey,
  AuditLog,
  DataResponse,
  DeletionRequest,
  ListResponse,
  Project,
  ProjectMember,
  Usage,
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
import { ErrorPanel, LoadingBlock, PageHeader } from '@/components/page'

export function SettingsPage() {
  const { project, env, environments, apps, app } = useProjectContext()
  const queryClient = useQueryClient()
  const [message, setMessage] = useState<string | null>(null)
  const [actionError, setActionError] = useState<string | null>(null)

  const membersQuery = useQuery({
    queryKey: ['project', project.id, 'members'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<ProjectMember>>(`/projects/${project.id}/members`, { signal }),
  })
  const keysQuery = useQuery({
    queryKey: ['project', project.id, 'keys'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<ApiKey>>(`/projects/${project.id}/keys`, { signal }),
  })
  const usageQuery = useQuery({
    queryKey: ['project', project.id, 'usage'],
    queryFn: ({ signal }) =>
      apiRequest<DataResponse<Usage>>(`/projects/${project.id}/usage`, { signal }),
  })
  const deletionsQuery = useQuery({
    queryKey: ['project', project.id, 'deletions'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<DeletionRequest>>(`/projects/${project.id}/deletions`, { signal }),
  })
  const auditQuery = useQuery({
    queryKey: ['project', project.id, 'audit-logs'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<AuditLog>>(`/projects/${project.id}/audit-logs`, {
        signal,
        query: { limit: 50 },
      }),
  })

  const [name, setName] = useState(project.name)
  const [timezone, setTimezone] = useState(project.timezone)
  const [status, setStatus] = useState(project.status)
  const [template, setTemplate] = useState(project.template)
  const updateProject = useMutation({
    mutationFn: () =>
      apiRequest<DataResponse<Project>>(`/projects/${project.id}`, {
        method: 'PATCH',
        body: { name, timezone, status, template },
      }),
    onSuccess: async (res) => {
      setActionError(null)
      setMessage('项目设置已更新')
      queryClient.setQueryData(['project', project.id], res)
      await queryClient.invalidateQueries({ queryKey: ['project', project.id] })
      await queryClient.invalidateQueries({ queryKey: ['projects'] })
    },
    onError: (error) => setActionError(friendlyError(error)),
  })

  const [memberEmail, setMemberEmail] = useState('')
  const [memberRole, setMemberRole] = useState('analyst')
  const addMember = useMutation({
    mutationFn: () =>
      apiRequest<DataResponse<ProjectMember>>(`/projects/${project.id}/members`, {
        method: 'POST',
        body: { email: memberEmail, role: memberRole },
      }),
    onSuccess: async () => {
      setMemberEmail('')
      setActionError(null)
      setMessage('成员已添加/更新')
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'members'] })
    },
    onError: (error) => setActionError(friendlyError(error)),
  })
  const removeMember = useMutation({
    mutationFn: (accountId: string) =>
      apiRequest<void>(`/projects/${project.id}/members/${accountId}`, { method: 'DELETE' }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'members'] })
    },
    onError: (error) => setActionError(friendlyError(error)),
  })

  const [keyName, setKeyName] = useState('')
  const [keyKind, setKeyKind] = useState<'client' | 'server'>('client')
  const [keyAppId, setKeyAppId] = useState(app?.id ?? '')
  const [keyEnvId, setKeyEnvId] = useState(env.id)
  const [createdKey, setCreatedKey] = useState<string | null>(null)
  const createKey = useMutation({
    mutationFn: () =>
      apiRequest<DataResponse<ApiKey>>(`/projects/${project.id}/keys`, {
        method: 'POST',
        body: {
          application_id: keyAppId,
          environment_id: keyEnvId,
          kind: keyKind,
          name: keyName || `${keyKind} key`,
        },
      }),
    onSuccess: async (res) => {
      setCreatedKey(res.data.key ?? null)
      setKeyName('')
      setActionError(null)
      setMessage('凭据已创建，明文仅展示一次')
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'keys'] })
    },
    onError: (error) => setActionError(friendlyError(error)),
  })
  const revokeKey = useMutation({
    mutationFn: (keyId: string) =>
      apiRequest<DataResponse<unknown>>(`/projects/${project.id}/keys/${keyId}/revoke`, {
        method: 'POST',
      }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'keys'] })
    },
    onError: (error) => setActionError(friendlyError(error)),
  })

  const [deleteAnonId, setDeleteAnonId] = useState('')
  const [deleteAppId, setDeleteAppId] = useState(app?.id ?? '')
  const [deleteEnvId, setDeleteEnvId] = useState(env.id)
  const [deleteReceipt, setDeleteReceipt] = useState<string | null>(null)
  const requestDeletion = useMutation({
    mutationFn: () =>
      apiRequest<{ receipt: string; stage: string }>(`/projects/${project.id}/deletions`, {
        method: 'POST',
        body: {
          application_id: deleteAppId,
          environment_id: deleteEnvId,
          anonymous_id: deleteAnonId.trim(),
        },
      }),
    onSuccess: async (res) => {
      setDeleteReceipt(res.receipt)
      setDeleteAnonId('')
      setActionError(null)
      setMessage(`删除任务已受理（${res.stage}），回执交给用户后不再展示`)
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'deletions'] })
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'audit-logs'] })
    },
    onError: (error) => setActionError(friendlyError(error)),
  })

  const submitMember = (event: FormEvent) => {
    event.preventDefault()
    if (memberEmail.trim()) addMember.mutate()
  }
  const submitKey = (event: FormEvent) => {
    event.preventDefault()
    if (keyAppId && keyEnvId) createKey.mutate()
  }
  const submitDeletion = (event: FormEvent) => {
    event.preventDefault()
    if (deleteAnonId.trim()) requestDeletion.mutate()
  }

  const usage = usageQuery.data?.data
  const members = membersQuery.data?.data ?? []
  const keys = keysQuery.data?.data ?? []
  const deletions = deletionsQuery.data?.data ?? []
  const auditLogs = auditQuery.data?.data ?? []

  return (
    <div className="space-y-5">
      <PageHeader
        title="项目设置"
        description="时区、成员、凭据、用量、删除任务与审计。敏感操作需要二次确认并记录审计；生产默认禁止原始导出。"
      />

      {actionError && (
        <Alert variant="destructive">
          <AlertTitle>操作失败</AlertTitle>
          <AlertDescription>{actionError}</AlertDescription>
        </Alert>
      )}
      {message && (
        <Alert>
          <AlertTitle>操作结果</AlertTitle>
          <AlertDescription>{message}</AlertDescription>
        </Alert>
      )}

      <div className="grid gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>项目配置</CardTitle>
            <CardDescription>
              时区变更会影响统计自然日口径；不会静默移动历史日期，需要重新核对。
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form
              className="space-y-2"
              onSubmit={(event) => {
                event.preventDefault()
                if (window.confirm('确认更新项目设置？')) updateProject.mutate()
              }}
            >
              <Input
                aria-label="项目名称"
                value={name}
                onChange={(event) => setName(event.target.value)}
              />
              <Input
                aria-label="项目时区"
                value={timezone}
                onChange={(event) => setTimezone(event.target.value)}
              />
              <div className="grid gap-2 sm:grid-cols-2">
                <Select
                  value={template}
                  onValueChange={(v) => setTemplate(v as Project['template'])}
                >
                  <SelectTrigger aria-label="项目模板">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="general">general</SelectItem>
                    <SelectItem value="utility">utility</SelectItem>
                    <SelectItem value="community">community</SelectItem>
                  </SelectContent>
                </Select>
                <Select value={status} onValueChange={(v) => setStatus(v as Project['status'])}>
                  <SelectTrigger aria-label="项目状态">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="active">active（接收采集）</SelectItem>
                    <SelectItem value="disabled">disabled（停止采集）</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <Button type="submit" size="sm" disabled={updateProject.isPending}>
                保存项目设置
              </Button>
            </form>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>用量</CardTitle>
            <CardDescription>只读计数，不包含用户载荷。</CardDescription>
          </CardHeader>
          <CardContent className="space-y-2 text-sm">
            {usageQuery.isPending && <LoadingBlock rows={2} />}
            {usageQuery.isError && <ErrorPanel error={usageQuery.error} />}
            {usage && (
              <dl className="grid grid-cols-3 gap-2">
                <div className="rounded-md border p-2">
                  <dt className="text-xs text-muted-foreground">已入库事件</dt>
                  <dd className="font-heading text-lg font-semibold tabular-nums">
                    {usage.event_count}
                  </dd>
                </div>
                <div className="rounded-md border p-2">
                  <dt className="text-xs text-muted-foreground">安装</dt>
                  <dd className="font-heading text-lg font-semibold tabular-nums">
                    {usage.installation_count}
                  </dd>
                </div>
                <div className="rounded-md border p-2">
                  <dt className="text-xs text-muted-foreground">批次</dt>
                  <dd className="font-heading text-lg font-semibold tabular-nums">
                    {usage.batch_count}
                  </dd>
                </div>
              </dl>
            )}
            <p className="text-xs text-muted-foreground">
              项目模板：{project.template} · 事件目录：{project.catalog_template} · 身份模式：
              {project.identity_mode}
            </p>
          </CardContent>
        </Card>
      </div>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <UserPlus className="size-4" aria-hidden="true" />
            成员与角色
          </CardTitle>
          <CardDescription>
            项目管理员、开发、分析、只读四类角色；空间所有者不自动绕过项目明细授权。
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <form className="flex flex-wrap gap-2" onSubmit={submitMember}>
            <Input
              aria-label="成员邮箱"
              type="email"
              placeholder="成员邮箱"
              value={memberEmail}
              onChange={(event) => setMemberEmail(event.target.value)}
              className="max-w-xs"
            />
            <Select value={memberRole} onValueChange={setMemberRole}>
              <SelectTrigger aria-label="成员角色" className="w-[160px]">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="project_admin">项目管理员</SelectItem>
                <SelectItem value="developer">开发</SelectItem>
                <SelectItem value="analyst">分析</SelectItem>
                <SelectItem value="viewer">只读</SelectItem>
              </SelectContent>
            </Select>
            <Button type="submit" size="sm" disabled={addMember.isPending || !memberEmail.trim()}>
              添加/更新成员
            </Button>
          </form>
          {membersQuery.isPending && <LoadingBlock rows={2} />}
          {membersQuery.isError && <ErrorPanel error={membersQuery.error} />}
          {members.length > 0 && (
            <div className="overflow-x-auto rounded-lg border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>账号 ID</TableHead>
                    <TableHead>角色</TableHead>
                    <TableHead>加入时间</TableHead>
                    <TableHead />
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {members.map((member) => (
                    <TableRow key={member.account_id}>
                      <TableCell className="font-mono text-xs">{member.account_id}</TableCell>
                      <TableCell>
                        <Badge variant="outline">{member.role}</Badge>
                      </TableCell>
                      <TableCell>{formatDateTime(member.created_at)}</TableCell>
                      <TableCell className="text-right">
                        <Button
                          size="sm"
                          variant="outline"
                          disabled={removeMember.isPending || member.role === 'project_admin'}
                          onClick={() => {
                            if (window.confirm('确认移除该成员？'))
                              removeMember.mutate(member.account_id)
                          }}
                        >
                          移除
                        </Button>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <KeyRound className="size-4" aria-hidden="true" />
            采集凭据
          </CardTitle>
          <CardDescription>
            Key 固定绑定项目/应用/环境/来源，只存验证摘要；撤销立即生效，轮换只创建新 Key。
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <form className="flex flex-wrap items-end gap-2" onSubmit={submitKey}>
            <Input
              aria-label="凭据名称"
              placeholder="凭据名称"
              value={keyName}
              onChange={(event) => setKeyName(event.target.value)}
              className="max-w-[180px]"
            />
            <Select value={keyAppId} onValueChange={setKeyAppId}>
              <SelectTrigger aria-label="绑定应用" className="w-[150px]">
                <SelectValue placeholder="应用" />
              </SelectTrigger>
              <SelectContent>
                {apps.map((item) => (
                  <SelectItem key={item.id} value={item.id}>
                    {item.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Select value={keyEnvId} onValueChange={setKeyEnvId}>
              <SelectTrigger aria-label="绑定环境" className="w-[150px]">
                <SelectValue placeholder="环境" />
              </SelectTrigger>
              <SelectContent>
                {environments.map((item) => (
                  <SelectItem key={item.id} value={item.id}>
                    {item.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Select value={keyKind} onValueChange={(v) => setKeyKind(v as 'client' | 'server')}>
              <SelectTrigger aria-label="凭据类别" className="w-[120px]">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="client">client</SelectItem>
                <SelectItem value="server">server</SelectItem>
              </SelectContent>
            </Select>
            <Button
              type="submit"
              size="sm"
              disabled={createKey.isPending || !keyAppId || !keyEnvId}
            >
              创建凭据
            </Button>
          </form>
          {createdKey && (
            <Alert>
              <ShieldAlert aria-hidden="true" />
              <AlertTitle>请立即保存该明文 Key（仅显示一次）</AlertTitle>
              <AlertDescription>
                <code className="block rounded bg-muted p-2 font-mono text-xs break-all">
                  {createdKey}
                </code>
              </AlertDescription>
            </Alert>
          )}
          {keysQuery.isPending && <LoadingBlock rows={2} />}
          {keysQuery.isError && <ErrorPanel error={keysQuery.error} />}
          {keys.length > 0 && (
            <div className="overflow-x-auto rounded-lg border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>类别</TableHead>
                    <TableHead>名称</TableHead>
                    <TableHead>前缀</TableHead>
                    <TableHead>创建时间</TableHead>
                    <TableHead>状态</TableHead>
                    <TableHead />
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {keys.map((key) => (
                    <TableRow key={key.id}>
                      <TableCell>
                        <Badge variant="outline">{key.kind}</Badge>
                      </TableCell>
                      <TableCell>{key.name || '—'}</TableCell>
                      <TableCell className="font-mono text-xs">{key.prefix}</TableCell>
                      <TableCell>{formatDateTime(key.created_at)}</TableCell>
                      <TableCell>
                        {key.revoked_at ? (
                          <Badge variant="destructive">已吊销</Badge>
                        ) : (
                          <Badge>有效</Badge>
                        )}
                      </TableCell>
                      <TableCell className="text-right">
                        {!key.revoked_at && (
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={revokeKey.isPending}
                            onClick={() => {
                              if (window.confirm('吊销后该 Key 立即不可用，确认继续？')) {
                                revokeKey.mutate(key.id)
                              }
                            }}
                          >
                            吊销
                          </Button>
                        )}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Trash2 className="size-4" aria-hidden="true" />
            删除申请与任务
          </CardTitle>
          <CardDescription>
            删除先封锁写入，再清理热库、队列与可关联派生数据；回执只展示阶段与完成时间，凭证不进入
            URL 或日志。
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <form className="flex flex-wrap items-end gap-2" onSubmit={submitDeletion}>
            <Input
              aria-label="待删除 anonymous_id"
              placeholder="anonymous_id（UUID）"
              value={deleteAnonId}
              onChange={(event) => setDeleteAnonId(event.target.value)}
              className="max-w-xs"
            />
            <Select value={deleteAppId} onValueChange={setDeleteAppId}>
              <SelectTrigger aria-label="删除应用" className="w-[150px]">
                <SelectValue placeholder="应用" />
              </SelectTrigger>
              <SelectContent>
                {apps.map((item) => (
                  <SelectItem key={item.id} value={item.id}>
                    {item.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Select value={deleteEnvId} onValueChange={setDeleteEnvId}>
              <SelectTrigger aria-label="删除环境" className="w-[150px]">
                <SelectValue placeholder="环境" />
              </SelectTrigger>
              <SelectContent>
                {environments.map((item) => (
                  <SelectItem key={item.id} value={item.id}>
                    {item.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Button
              type="submit"
              size="sm"
              variant="destructive"
              disabled={requestDeletion.isPending || !deleteAnonId.trim() || !deleteAppId}
              onClick={(event) => {
                if (!window.confirm('确认提交删除申请？该操作不可撤销。')) event.preventDefault()
              }}
            >
              提交删除申请
            </Button>
          </form>
          {deleteReceipt && (
            <Alert>
              <AlertTitle>删除回执（交给用户，不写入日志）</AlertTitle>
              <AlertDescription className="font-mono text-xs break-all">
                {deleteReceipt}
              </AlertDescription>
            </Alert>
          )}
          {deletionsQuery.isPending && <LoadingBlock rows={2} />}
          {deletionsQuery.isError && <ErrorPanel error={deletionsQuery.error} />}
          {deletions.length > 0 && (
            <div className="overflow-x-auto rounded-lg border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>任务</TableHead>
                    <TableHead>阶段</TableHead>
                    <TableHead>环境</TableHead>
                    <TableHead>申请时间</TableHead>
                    <TableHead>完成时间</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {deletions.map((request) => (
                    <TableRow key={request.id}>
                      <TableCell className="font-mono text-xs">{request.id.slice(0, 8)}</TableCell>
                      <TableCell>
                        <Badge variant={request.stage === 'completed' ? 'default' : 'outline'}>
                          {request.stage}
                        </Badge>
                      </TableCell>
                      <TableCell className="font-mono text-xs">
                        {request.environment_id.slice(0, 8)}
                      </TableCell>
                      <TableCell>{formatDateTime(request.requested_at)}</TableCell>
                      <TableCell>{formatDateTime(request.completed_at)}</TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>审计日志</CardTitle>
          <CardDescription>记录成功与拒绝的敏感操作，不保存凭据值或载荷。</CardDescription>
        </CardHeader>
        <CardContent>
          {auditQuery.isPending && <LoadingBlock rows={2} />}
          {auditQuery.isError && <ErrorPanel error={auditQuery.error} />}
          {auditQuery.isSuccess && auditLogs.length === 0 && (
            <p className="text-sm text-muted-foreground">暂无审计记录。</p>
          )}
          {auditLogs.length > 0 && (
            <div className="overflow-x-auto rounded-lg border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>时间</TableHead>
                    <TableHead>操作</TableHead>
                    <TableHead>对象</TableHead>
                    <TableHead>结果</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {auditLogs.map((log) => (
                    <TableRow key={log.id}>
                      <TableCell>{formatDateTime(log.created_at)}</TableCell>
                      <TableCell className="font-mono text-xs">{log.action}</TableCell>
                      <TableCell className="font-mono text-xs">
                        {log.target_type}
                        {log.target_id ? ` · ${log.target_id.slice(0, 8)}` : ''}
                      </TableCell>
                      <TableCell>
                        <Badge variant={log.result === 'success' ? 'default' : 'destructive'}>
                          {log.result}
                        </Badge>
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
