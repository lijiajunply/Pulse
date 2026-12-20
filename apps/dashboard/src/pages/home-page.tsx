import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from 'react-router'
import { Activity, ArrowRight, LogOut, Plus } from 'lucide-react'
import { apiRequest } from '@/lib/api'
import { useDevLogin, useLogout, useSession } from '@/lib/auth'
import { checkHealth } from '@/lib/health'
import { formatDateTime, friendlyError } from '@/lib/format'
import type { DataResponse, ListResponse, Project, Workspace } from '@/lib/types'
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
import { Skeleton } from '@/components/ui/skeleton'

function LoginPanel() {
  const [email, setEmail] = useState('dev@local.test')
  const login = useDevLogin()
  return (
    <Card className="max-w-lg">
      <CardHeader>
        <CardTitle>管理会话</CardTitle>
        <CardDescription>
          管理 API 需要登录。生产环境使用独立 OIDC 会话；本地开发可使用仅限 development 的替代身份。
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        <form
          className="flex flex-wrap gap-2"
          onSubmit={(event) => {
            event.preventDefault()
            login.mutate(email)
          }}
        >
          <Input
            aria-label="开发账号邮箱"
            type="email"
            value={email}
            onChange={(event) => setEmail(event.target.value)}
            placeholder="dev@local.test"
            className="min-w-[220px] flex-1"
          />
          <Button type="submit" disabled={login.isPending || !email}>
            {login.isPending ? '登录中…' : '本地开发登录'}
          </Button>
        </form>
        {login.isError && (
          <Alert variant="destructive">
            <AlertTitle>登录不可用</AlertTitle>
            <AlertDescription>{friendlyError(login.error)}</AlertDescription>
          </Alert>
        )}
        <p className="text-xs text-muted-foreground">
          本地替代身份仅在 APP_ENV=development/test 生效，生产环境配置会拒绝启用。
        </p>
      </CardContent>
    </Card>
  )
}

export function HomePage() {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const session = useSession()
  const logout = useLogout()
  const authed = session.isSuccess && Boolean(session.data?.data)

  const healthQuery = useQuery({
    queryKey: ['system-health'],
    queryFn: ({ signal }) => checkHealth(signal),
    retry: false,
    refetchInterval: 30_000,
  })

  const workspacesQuery = useQuery({
    queryKey: ['workspaces'],
    queryFn: ({ signal }) => apiRequest<ListResponse<Workspace>>('/workspaces', { signal }),
    enabled: authed,
  })
  const projectsQuery = useQuery({
    queryKey: ['projects'],
    queryFn: ({ signal }) => apiRequest<ListResponse<Project>>('/projects', { signal }),
    enabled: authed,
  })

  const [wsName, setWsName] = useState('')
  const [wsSlug, setWsSlug] = useState('')
  const createWorkspace = useMutation({
    mutationFn: () =>
      apiRequest<DataResponse<Workspace>>('/workspaces', {
        method: 'POST',
        body: { name: wsName, ...(wsSlug ? { slug: wsSlug } : {}) },
      }),
    onSuccess: async () => {
      setWsName('')
      setWsSlug('')
      await queryClient.invalidateQueries({ queryKey: ['workspaces'] })
    },
  })

  const [projectName, setProjectName] = useState('')
  const [projectSlug, setProjectSlug] = useState('')
  const [workspaceId, setWorkspaceId] = useState('')
  const [template, setTemplate] = useState<'general' | 'utility' | 'community'>('general')
  const [catalogTemplate, setCatalogTemplate] = useState<'lumaris' | 'marketours'>('lumaris')
  const [timezone, setTimezone] = useState('Asia/Shanghai')

  const createProject = useMutation({
    mutationFn: () =>
      apiRequest<DataResponse<Project>>('/projects', {
        method: 'POST',
        body: {
          workspace_id: workspaceId,
          name: projectName,
          ...(projectSlug ? { slug: projectSlug } : {}),
          template,
          catalog_template: catalogTemplate,
          timezone,
        },
      }),
    onSuccess: async (created) => {
      await queryClient.invalidateQueries({ queryKey: ['projects'] })
      navigate(`/p/${created.data.id}/setup`)
    },
  })

  const workspaces = workspacesQuery.data?.data ?? []
  const projects = projectsQuery.data?.data ?? []

  const submitWorkspace = (event: FormEvent) => {
    event.preventDefault()
    if (wsName.trim()) createWorkspace.mutate()
  }
  const submitProject = (event: FormEvent) => {
    event.preventDefault()
    if (projectName.trim() && workspaceId) createProject.mutate()
  }

  return (
    <div className="space-y-8">
      <section className="space-y-3">
        <p className="text-xs font-medium tracking-[0.18em] text-muted-foreground uppercase">
          Pulse Analytics
        </p>
        <h1 className="font-heading text-3xl font-semibold tracking-tight sm:text-4xl">
          工作空间与项目
        </h1>
        <p className="max-w-3xl text-sm leading-6 text-muted-foreground">
          按工作空间、项目、应用与环境隔离采集与查询。所有统计按事件发生时间（UTC
          存储、项目时区展示）计算。
        </p>
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="outline">API：{import.meta.env.VITE_API_BASE_URL || '/api/v1'}</Badge>
          <Badge variant={healthQuery.data?.state === 'ready' ? 'default' : 'destructive'}>
            {healthQuery.isPending
              ? '探测中…'
              : healthQuery.data?.state === 'ready'
                ? `服务就绪${healthQuery.data.env ? ` · ${healthQuery.data.env}` : ''}`
                : healthQuery.data?.detail || '未连接'}
          </Badge>
        </div>
      </section>

      {!authed && session.isPending && <Skeleton className="h-40 w-full max-w-lg" />}
      {!authed && !session.isPending && <LoginPanel />}

      {authed && (
        <>
          <div className="flex items-center justify-between gap-3">
            <div className="flex items-center gap-2 text-sm">
              <Activity className="size-4 text-muted-foreground" aria-hidden="true" />
              当前账号：{session.data?.data.email}
            </div>
            <Button
              variant="outline"
              size="sm"
              onClick={() => logout.mutate()}
              disabled={logout.isPending}
            >
              <LogOut aria-hidden="true" />
              退出
            </Button>
          </div>

          <section className="space-y-3">
            <h2 className="font-heading text-lg font-semibold">已授权项目</h2>
            {projectsQuery.isPending && <Skeleton className="h-24 w-full" />}
            {projectsQuery.isError && (
              <Alert variant="destructive">
                <AlertTitle>项目列表加载失败</AlertTitle>
                <AlertDescription>{friendlyError(projectsQuery.error)}</AlertDescription>
              </Alert>
            )}
            {projectsQuery.isSuccess && projects.length === 0 && (
              <Card>
                <CardHeader>
                  <CardTitle>还没有项目</CardTitle>
                  <CardDescription>先创建工作空间，再创建项目并进入接入向导。</CardDescription>
                </CardHeader>
              </Card>
            )}
            <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
              {projects.map((project) => (
                <Card key={project.id} size="sm">
                  <CardHeader>
                    <CardTitle className="flex items-center gap-2">
                      {project.name}
                      {project.status === 'disabled' && <Badge variant="destructive">已停止</Badge>}
                    </CardTitle>
                    <CardDescription>
                      {project.slug} · 模板 {project.template} · {project.catalog_template}
                    </CardDescription>
                  </CardHeader>
                  <CardContent className="space-y-3">
                    <div className="flex flex-wrap gap-1">
                      <Badge variant="outline">时区 {project.timezone}</Badge>
                      <Badge variant="outline">身份 {project.identity_mode}</Badge>
                    </div>
                    <p className="text-xs text-muted-foreground">
                      创建于 {formatDateTime(project.created_at)}
                    </p>
                    <Button asChild size="sm">
                      <Link to={`/p/${project.id}/overview`}>
                        进入项目
                        <ArrowRight aria-hidden="true" />
                      </Link>
                    </Button>
                  </CardContent>
                </Card>
              ))}
            </div>
          </section>

          <div className="grid gap-4 lg:grid-cols-2">
            <Card>
              <CardHeader>
                <CardTitle className="flex items-center gap-2">
                  <Plus className="size-4" aria-hidden="true" />
                  创建工作空间
                </CardTitle>
                <CardDescription>工作空间所有者或管理员可创建项目与成员。</CardDescription>
              </CardHeader>
              <CardContent>
                <form className="space-y-3" onSubmit={submitWorkspace}>
                  <Input
                    aria-label="工作空间名称"
                    placeholder="工作空间名称"
                    value={wsName}
                    onChange={(event) => setWsName(event.target.value)}
                  />
                  <Input
                    aria-label="工作空间 slug（可选）"
                    placeholder="slug（可选，小写字母/数字/-）"
                    value={wsSlug}
                    onChange={(event) => setWsSlug(event.target.value)}
                  />
                  <Button
                    type="submit"
                    size="sm"
                    disabled={createWorkspace.isPending || !wsName.trim()}
                  >
                    创建工作空间
                  </Button>
                  {createWorkspace.isError && (
                    <p className="text-xs text-destructive">
                      {friendlyError(createWorkspace.error)}
                    </p>
                  )}
                </form>
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle className="flex items-center gap-2">
                  <Plus className="size-4" aria-hidden="true" />
                  创建项目
                </CardTitle>
                <CardDescription>
                  自动初始化事件定义、development 与 production 环境。
                </CardDescription>
              </CardHeader>
              <CardContent>
                <form className="space-y-3" onSubmit={submitProject}>
                  <Select value={workspaceId} onValueChange={setWorkspaceId}>
                    <SelectTrigger aria-label="选择工作空间">
                      <SelectValue placeholder="选择工作空间" />
                    </SelectTrigger>
                    <SelectContent>
                      {workspaces.map((ws) => (
                        <SelectItem key={ws.id} value={ws.id}>
                          {ws.name}（{ws.slug}）
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  <Input
                    aria-label="项目名称"
                    placeholder="项目名称"
                    value={projectName}
                    onChange={(event) => setProjectName(event.target.value)}
                  />
                  <Input
                    aria-label="项目 slug（可选）"
                    placeholder="slug（可选）"
                    value={projectSlug}
                    onChange={(event) => setProjectSlug(event.target.value)}
                  />
                  <div className="grid gap-2 sm:grid-cols-2">
                    <Select
                      value={template}
                      onValueChange={(value) => setTemplate(value as typeof template)}
                    >
                      <SelectTrigger aria-label="项目模板">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="general">通用模板</SelectItem>
                        <SelectItem value="utility">工具模板</SelectItem>
                        <SelectItem value="community">社区模板</SelectItem>
                      </SelectContent>
                    </Select>
                    <Select
                      value={catalogTemplate}
                      onValueChange={(value) => setCatalogTemplate(value as typeof catalogTemplate)}
                    >
                      <SelectTrigger aria-label="事件目录模板">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="lumaris">光序（lumaris）</SelectItem>
                        <SelectItem value="marketours">MarketOurs</SelectItem>
                      </SelectContent>
                    </Select>
                  </div>
                  <Input
                    aria-label="项目时区"
                    placeholder="Asia/Shanghai"
                    value={timezone}
                    onChange={(event) => setTimezone(event.target.value)}
                  />
                  <Button
                    type="submit"
                    size="sm"
                    disabled={createProject.isPending || !projectName.trim() || !workspaceId}
                  >
                    创建项目并进入接入
                  </Button>
                  {createProject.isError && (
                    <p className="text-xs text-destructive">{friendlyError(createProject.error)}</p>
                  )}
                </form>
              </CardContent>
            </Card>
          </div>
        </>
      )}
    </div>
  )
}
