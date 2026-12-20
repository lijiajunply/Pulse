import { createContext, useContext, useMemo } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link, NavLink, Outlet, useNavigate, useParams, useSearchParams } from 'react-router'
import { apiRequest } from '@/lib/api'
import { friendlyError } from '@/lib/format'
import type { Application, DataResponse, Environment, ListResponse, Project } from '@/lib/types'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { cn } from '@/lib/utils'

interface ProjectContextValue {
  project: Project
  environments: Environment[]
  apps: Application[]
  env: Environment
  app: Application | undefined
  setEnvId: (id: string) => void
  setAppId: (id: string) => void
}

const ProjectContext = createContext<ProjectContextValue | null>(null)

export function useProjectContext(): ProjectContextValue {
  const value = useContext(ProjectContext)
  if (!value) throw new Error('useProjectContext must be used inside ProjectLayout')
  return value
}

const NAV_ITEMS = [
  { to: 'setup', label: '接入' },
  { to: 'overview', label: '概览' },
  { to: 'live', label: '实时' },
  { to: 'events', label: '事件字典' },
  { to: 'quality', label: '质量' },
  { to: 'config', label: '配置' },
  { to: 'performance', label: '性能' },
  { to: 'versions', label: '版本' },
  { to: 'insights', label: '分析' },
  { to: 'funnels', label: '漏斗' },
  { to: 'retention', label: '留存' },
  { to: 'dashboards', label: '看板' },
  { to: 'paths', label: '路径' },
  { to: 'cohorts', label: '分群' },
  { to: 'alerts', label: '告警与容量' },
  { to: 'settings', label: '设置' },
]

export function ProjectLayout() {
  const { projectId = '' } = useParams()
  const navigate = useNavigate()
  const [searchParams, setSearchParams] = useSearchParams()

  const projectQuery = useQuery({
    queryKey: ['project', projectId],
    queryFn: ({ signal }) =>
      apiRequest<DataResponse<Project>>(`/projects/${projectId}`, { signal }),
    enabled: Boolean(projectId),
  })
  const envQuery = useQuery({
    queryKey: ['project', projectId, 'environments'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<Environment>>(`/projects/${projectId}/environments`, { signal }),
    enabled: Boolean(projectId),
  })
  const appQuery = useQuery({
    queryKey: ['project', projectId, 'apps'],
    queryFn: ({ signal }) =>
      apiRequest<ListResponse<Application>>(`/projects/${projectId}/apps`, { signal }),
    enabled: Boolean(projectId),
  })
  const projectsQuery = useQuery({
    queryKey: ['projects'],
    queryFn: ({ signal }) => apiRequest<ListResponse<Project>>('/projects', { signal }),
  })

  const project = projectQuery.data?.data
  const environments = useMemo(() => envQuery.data?.data ?? [], [envQuery.data])
  const apps = useMemo(() => appQuery.data?.data ?? [], [appQuery.data])

  const envParam = searchParams.get('env')
  const appParam = searchParams.get('app')
  const env = useMemo(() => {
    if (environments.length === 0) return undefined
    return (
      environments.find((item) => item.id === envParam) ??
      environments.find((item) => item.is_default) ??
      environments[0]
    )
  }, [environments, envParam])
  const app = useMemo(() => {
    if (apps.length === 0) return undefined
    return apps.find((item) => item.id === appParam) ?? apps[0]
  }, [apps, appParam])

  const setEnvId = (id: string) => {
    const next = new URLSearchParams(searchParams)
    next.set('env', id)
    setSearchParams(next, { replace: true })
  }
  const setAppId = (id: string) => {
    const next = new URLSearchParams(searchParams)
    next.set('app', id)
    setSearchParams(next, { replace: true })
  }

  if (projectQuery.isPending || envQuery.isPending || appQuery.isPending) {
    return (
      <div className="space-y-4">
        <Skeleton className="h-10 w-1/2" />
        <Skeleton className="h-8 w-full" />
        <Skeleton className="h-64 w-full" />
      </div>
    )
  }

  if (projectQuery.isError || !project || !env) {
    return (
      <div className="space-y-4">
        <h1 className="font-heading text-xl font-semibold">无法访问项目</h1>
        <p className="text-sm text-muted-foreground">
          {projectQuery.isError
            ? friendlyError(projectQuery.error)
            : '项目不存在、无权访问或尚未配置环境。'}
        </p>
        <Button asChild variant="outline" size="sm">
          <Link to="/">返回工作空间</Link>
        </Button>
      </div>
    )
  }

  const context: ProjectContextValue = {
    project,
    environments,
    apps,
    env,
    app,
    setEnvId,
    setAppId,
  }

  return (
    <ProjectContext.Provider value={context}>
      <div className="space-y-5">
        <div className="space-y-3 rounded-xl border bg-muted/30 p-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-wrap items-center gap-2">
              <Select value={project.id} onValueChange={(id) => navigate(`/p/${id}/overview`)}>
                <SelectTrigger aria-label="切换项目" className="w-[220px]">
                  <SelectValue placeholder="选择项目" />
                </SelectTrigger>
                <SelectContent>
                  {(projectsQuery.data?.data ?? []).map((item) => (
                    <SelectItem key={item.id} value={item.id}>
                      {item.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {project.status === 'disabled' && <Badge variant="destructive">已停止采集</Badge>}
              <Badge variant="outline">模板 {project.template}</Badge>
              <Badge variant="outline">时区 {project.timezone}</Badge>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Select value={env.id} onValueChange={setEnvId}>
                <SelectTrigger aria-label="切换环境" className="w-[160px]">
                  <SelectValue placeholder="环境" />
                </SelectTrigger>
                <SelectContent>
                  {environments.map((item) => (
                    <SelectItem key={item.id} value={item.id}>
                      {item.name}（{item.slug}）
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Select value={app?.id ?? ''} onValueChange={setAppId}>
                <SelectTrigger aria-label="切换应用" className="w-[180px]">
                  <SelectValue placeholder="应用" />
                </SelectTrigger>
                <SelectContent>
                  {apps.map((item) => (
                    <SelectItem key={item.id} value={item.id}>
                      {item.name}（{item.platform}）
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>
          <nav aria-label="项目导航" className="flex flex-wrap gap-1">
            {NAV_ITEMS.map((item) => (
              <NavLink
                key={item.to}
                to={`/p/${project.id}/${item.to}${searchParams.toString() ? `?${searchParams.toString()}` : ''}`}
                className={({ isActive }) =>
                  cn(
                    'rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors',
                    isActive
                      ? 'bg-primary text-primary-foreground'
                      : 'text-muted-foreground hover:bg-muted hover:text-foreground',
                  )
                }
              >
                {item.label}
              </NavLink>
            ))}
          </nav>
        </div>
        {apps.length === 0 && (
          <p className="rounded-lg border border-dashed p-3 text-sm text-muted-foreground">
            当前项目尚无应用，请先到「接入」创建应用与采集凭据。
          </p>
        )}
        <div key={project.id}>
          <Outlet />
        </div>
      </div>
    </ProjectContext.Provider>
  )
}
