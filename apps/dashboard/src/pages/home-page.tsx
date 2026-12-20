import { useQuery } from '@tanstack/react-query'
import {
  Activity,
  BarChart3,
  CircleAlert,
  CircleCheck,
  Layers,
  Palette,
  RefreshCw,
  Route,
  Server,
} from 'lucide-react'
import { checkHealth } from '@/lib/health'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'

const STACKS = [
  {
    title: '前端基础',
    icon: Layers,
    description: 'React 19 · TypeScript · Vite 8',
    detail: '严格类型检查、路径别名 @/*、开发代理与生产构建已配置。',
  },
  {
    title: '组件与主题',
    icon: Palette,
    description: 'Tailwind CSS 4 · shadcn/ui (Radix)',
    detail: 'CSS 变量主题、浅色/深色模式与基础组件已就绪。',
  },
  {
    title: '数据与图表',
    icon: BarChart3,
    description: 'TanStack Query · TanStack Table · ECharts',
    detail: '查询缓存、表格与可视化依赖已安装，等待业务模块接入。',
  },
  {
    title: '路由与工程化',
    icon: Route,
    description: 'React Router · oxlint · Prettier · pnpm workspace',
    detail: '预留 /p/:projectId 项目路由，统一 lint 与格式化配置。',
  },
]

export function HomePage() {
  const healthQuery = useQuery({
    queryKey: ['system-health'],
    queryFn: ({ signal }) => checkHealth(signal),
    retry: false,
  })

  const health = healthQuery.data
  const apiBaseUrl = import.meta.env.VITE_API_BASE_URL || '/api/v1'
  const proxyTarget = import.meta.env.VITE_API_PROXY_TARGET || 'http://127.0.0.1:8080'

  return (
    <div className="space-y-10">
      <section className="space-y-3">
        <p className="text-xs font-medium tracking-[0.18em] text-muted-foreground uppercase">
          Pulse Analytics
        </p>
        <h1 className="font-heading text-3xl font-semibold tracking-tight sm:text-4xl">
          管理后台基础配置
        </h1>
        <p className="max-w-2xl text-sm leading-6 text-muted-foreground">
          前端工程已按设计文档完成基础配置。本页仅用于验证开发环境与后端连通性，不展示任何业务数据。
        </p>
      </section>

      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="space-y-1">
              <CardTitle className="flex items-center gap-2">
                <Server className="size-4 text-muted-foreground" aria-hidden="true" />
                后端连通性
              </CardTitle>
              <CardDescription>
                通过 Vite 开发代理请求 GET /readyz 检查 API 与数据库状态
              </CardDescription>
            </div>
            <HealthBadge state={health?.state} loading={healthQuery.isPending} />
          </div>
        </CardHeader>
        <CardContent className="space-y-4">
          {healthQuery.isPending ? (
            <div className="space-y-2" aria-label="正在检测后端状态">
              <Skeleton className="h-4 w-2/3" />
              <Skeleton className="h-4 w-1/2" />
            </div>
          ) : (
            <HealthDetail
              state={health?.state}
              detail={health && health.state !== 'ready' ? health.detail : undefined}
              env={health && health.state === 'ready' ? health.env : undefined}
            />
          )}

          <dl className="grid gap-2 rounded-lg border bg-muted/40 p-3 text-xs sm:grid-cols-2">
            <div className="space-y-0.5">
              <dt className="text-muted-foreground">管理 API 基地址</dt>
              <dd className="font-mono break-all">{apiBaseUrl}</dd>
            </div>
            <div className="space-y-0.5">
              <dt className="text-muted-foreground">开发代理目标</dt>
              <dd className="font-mono break-all">{proxyTarget}</dd>
            </div>
          </dl>

          <Button
            variant="outline"
            size="sm"
            onClick={() => void healthQuery.refetch()}
            disabled={healthQuery.isFetching}
          >
            <RefreshCw
              className={healthQuery.isFetching ? 'animate-spin' : undefined}
              aria-hidden="true"
            />
            重新检测
          </Button>
        </CardContent>
      </Card>

      <section className="space-y-4">
        <div className="flex items-center gap-2">
          <Activity className="size-4 text-muted-foreground" aria-hidden="true" />
          <h2 className="text-sm font-medium">已配置能力</h2>
        </div>
        <div className="grid gap-4 sm:grid-cols-2">
          {STACKS.map((stack) => (
            <Card key={stack.title} size="sm">
              <CardHeader>
                <div className="flex items-center gap-2">
                  <stack.icon className="size-4 text-muted-foreground" aria-hidden="true" />
                  <CardTitle>{stack.title}</CardTitle>
                </div>
                <CardDescription>{stack.description}</CardDescription>
              </CardHeader>
              <CardContent>
                <p className="text-sm leading-6 text-muted-foreground">{stack.detail}</p>
              </CardContent>
            </Card>
          ))}
        </div>
      </section>
    </div>
  )
}

function HealthBadge({ state, loading }: { state?: string; loading?: boolean }) {
  if (loading) {
    return <Badge variant="outline">检测中…</Badge>
  }
  if (state === 'ready') {
    return (
      <Badge>
        <CircleCheck aria-hidden="true" />
        已就绪
      </Badge>
    )
  }
  return (
    <Badge variant="destructive">
      <CircleAlert aria-hidden="true" />
      {state === 'not-ready' ? '数据库不可用' : '未连接'}
    </Badge>
  )
}

function HealthDetail({ state, detail, env }: { state?: string; detail?: string; env?: string }) {
  if (state === 'ready') {
    return (
      <p className="text-sm leading-6 text-muted-foreground">
        API 与数据库均可用{env ? `（环境：${env}）` : ''}。Vite 代理转发正常。
      </p>
    )
  }
  return (
    <p className="text-sm leading-6 text-muted-foreground">
      {detail || '后端尚未响应。'}
      {state !== 'not-ready' && ' 启动 Go API 后点击“重新检测”。'}
    </p>
  )
}
