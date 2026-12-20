import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Copy, KeyRound, ShieldAlert } from 'lucide-react'
import { useProjectContext } from '@/app/project-layout'
import { apiRequest, ApiError } from '@/lib/api'
import { friendlyError } from '@/lib/format'
import type {
  ApiKey,
  Application,
  DataResponse,
  Environment,
  ListResponse,
  QualityResponse,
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
import { ErrorPanel, LoadingBlock, PageHeader } from '@/components/page'

interface CreatedKey extends ApiKey {
  key: string
}

export function SetupPage() {
  const { project, env, app, apps, environments } = useProjectContext()
  const queryClient = useQueryClient()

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
  const qualityQuery = useQuery({
    queryKey: ['project', project.id, 'quality', env.id, app?.id ?? 'all', 'setup'],
    queryFn: ({ signal }) =>
      apiRequest<QualityResponse>(`/projects/${project.id}/quality`, {
        signal,
        query: {
          environment_id: env.id,
          ...(app ? { application_id: app.id } : {}),
        },
      }),
  })

  const [appName, setAppName] = useState('')
  const [appSlug, setAppSlug] = useState('')
  const [platform, setPlatform] = useState('flutter')
  const createApp = useMutation({
    mutationFn: () =>
      apiRequest<DataResponse<Application>>(`/projects/${project.id}/apps`, {
        method: 'POST',
        body: {
          name: appName,
          ...(appSlug ? { slug: appSlug } : {}),
          platform,
        },
      }),
    onSuccess: async () => {
      setAppName('')
      setAppSlug('')
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'apps'] })
    },
  })

  const [keyName, setKeyName] = useState('')
  const [keyAppId, setKeyAppId] = useState(app?.id ?? '')
  const [keyEnvId, setKeyEnvId] = useState(env.id)
  const [keyKind, setKeyKind] = useState<'client' | 'server'>('client')
  const [createdKey, setCreatedKey] = useState<CreatedKey | null>(null)
  const createKey = useMutation({
    mutationFn: () =>
      apiRequest<DataResponse<CreatedKey>>(`/projects/${project.id}/keys`, {
        method: 'POST',
        body: {
          application_id: keyAppId || app?.id,
          environment_id: keyEnvId,
          kind: keyKind,
          name: keyName || `${keyKind} key`,
        },
      }),
    onSuccess: async (payload) => {
      setCreatedKey(payload.data)
      setKeyName('')
      await queryClient.invalidateQueries({ queryKey: ['project', project.id, 'keys'] })
    },
  })

  const submitApp = (event: FormEvent) => {
    event.preventDefault()
    if (appName.trim()) createApp.mutate()
  }
  const submitKey = (event: FormEvent) => {
    event.preventDefault()
    if ((keyAppId || app?.id) && keyEnvId) createKey.mutate()
  }

  const keys = keysQuery.data?.data ?? []
  const usage = usageQuery.data?.data
  const settingsError = (error: unknown) =>
    error instanceof ApiError && error.status === 403
      ? '当前角色没有执行该操作的权限（需要项目管理员）'
      : friendlyError(error)

  const quality = qualityQuery.data
  const receive = quality?.data.receive
  let statusLabel = '未检测到请求'
  let statusDetail = '完成下方 Key 配置并发送一条事件后，这里会显示接收状态。'
  let statusVariant: 'default' | 'secondary' | 'destructive' | 'outline' = 'secondary'
  if (qualityQuery.isError) {
    statusLabel = '认证或权限失败'
    statusDetail = friendlyError(qualityQuery.error)
    statusVariant = 'destructive'
  } else if (receive && receive.input > 0 && receive.accepted === 0 && receive.rejected > 0) {
    statusLabel = '请求已到达但格式被拒绝'
    statusDetail = `最近窗口拒绝 ${receive.rejected} 条，请检查字段、枚举或敏感字段：${receive.reasons.map((r) => r.reason).join('、') || '查看质量页'}`
    statusVariant = 'destructive'
  } else if (usage && usage.event_count > 0) {
    statusLabel = '首条有效事件已落库'
    statusDetail = `事件总数 ${usage.event_count}，批次 ${usage.batch_count}。后台聚合完成后概览会出现统计。`
    statusVariant = 'default'
  } else if (receive && receive.input > 0) {
    statusLabel = '已接收，等待落库确认'
    statusDetail = `输入 ${receive.input}，已接受 ${receive.accepted}。`
  }

  const snippet = `import 'package:pulse_flutter/pulse_flutter.dart';

final pulse = await Pulse.initialize(PulseOptions(
  endpoint: '${window.location.origin}',
  apiKey: '<YOUR_CLIENT_KEY>',
  scopeAlias: '${project.slug}/${env.slug}/${app?.slug ?? 'app'}',
  appVersion: '1.0.0',
  appBuild: '1',
  platform: '${app?.platform === 'web' ? 'web' : 'ios'}',
));

await pulse.optIn();
await pulse.track('app_startup_completed', properties: {'duration_ms': 420});`

  return (
    <div className="space-y-6">
      <PageHeader
        title="接入向导"
        description={`项目 ${project.name} · 默认环境 ${env.name}（${env.slug}）· 所有 Key 唯一绑定项目/应用/环境/来源。`}
      />

      <Card>
        <CardHeader>
          <CardTitle>接入状态</CardTitle>
          <CardDescription>
            首条有效测试事件落库才点亮接入状态；未收到请求、认证失败、格式拒绝与已落库分开显示。
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant={statusVariant}>{statusLabel}</Badge>
            <Badge variant="outline">应用 {apps.length}</Badge>
            <Badge variant="outline">环境 {environments.length}</Badge>
            <Badge variant="outline">已入库事件 {usage?.event_count ?? 0}</Badge>
          </div>
          <p className="text-sm text-muted-foreground">{statusDetail}</p>
          {quality?.warnings.includes('no_data') && (
            <p className="text-xs text-muted-foreground">
              当前窗口尚无样本（no_data），与真实零值分开显示。
            </p>
          )}
        </CardContent>
      </Card>

      <div className="grid gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>1. 创建应用</CardTitle>
            <CardDescription>
              iOS 与 Android 同属一个 Flutter 应用，平台由事件上下文区分。
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-3">
            <form className="space-y-2" onSubmit={submitApp}>
              <Input
                aria-label="应用名称"
                placeholder="应用名称（如 光序 Flutter）"
                value={appName}
                onChange={(event) => setAppName(event.target.value)}
              />
              <Input
                aria-label="应用 slug"
                placeholder="slug（可选）"
                value={appSlug}
                onChange={(event) => setAppSlug(event.target.value)}
              />
              <Select value={platform} onValueChange={setPlatform}>
                <SelectTrigger aria-label="应用平台">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="flutter">Flutter</SelectItem>
                  <SelectItem value="ios">iOS</SelectItem>
                  <SelectItem value="android">Android</SelectItem>
                  <SelectItem value="web">Web</SelectItem>
                  <SelectItem value="api">服务端 API</SelectItem>
                  <SelectItem value="other">其他</SelectItem>
                </SelectContent>
              </Select>
              <Button type="submit" size="sm" disabled={createApp.isPending || !appName.trim()}>
                创建应用
              </Button>
              {createApp.isError && (
                <p className="text-xs text-destructive">{settingsError(createApp.error)}</p>
              )}
            </form>
            {apps.length > 0 && (
              <ul className="space-y-1 text-xs text-muted-foreground">
                {apps.map((item) => (
                  <li key={item.id}>
                    {item.name} · {item.slug} · {item.platform}
                  </li>
                ))}
              </ul>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2">
              <KeyRound className="size-4" aria-hidden="true" />
              2. 创建采集凭据
            </CardTitle>
            <CardDescription>
              客户端 Key 仅用于采集与配置读取；服务端 Key 仅允许可信事实。明文只展示一次。
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-3">
            <form className="space-y-2" onSubmit={submitKey}>
              <Input
                aria-label="凭据名称"
                placeholder="凭据名称（可选）"
                value={keyName}
                onChange={(event) => setKeyName(event.target.value)}
              />
              <div className="grid gap-2 sm:grid-cols-2">
                <Select value={keyAppId || app?.id || ''} onValueChange={setKeyAppId}>
                  <SelectTrigger aria-label="凭据绑定应用">
                    <SelectValue placeholder="选择应用" />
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
                  <SelectTrigger aria-label="凭据绑定环境">
                    <SelectValue placeholder="选择环境" />
                  </SelectTrigger>
                  <SelectContent>
                    {environments.map((item: Environment) => (
                      <SelectItem key={item.id} value={item.id}>
                        {item.name}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              <Select
                value={keyKind}
                onValueChange={(value) => setKeyKind(value as 'client' | 'server')}
              >
                <SelectTrigger aria-label="凭据来源类别">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="client">客户端 Key（client）</SelectItem>
                  <SelectItem value="server">服务端 Key（server）</SelectItem>
                </SelectContent>
              </Select>
              <Button
                type="submit"
                size="sm"
                disabled={createKey.isPending || (!keyAppId && !app) || !keyEnvId}
              >
                生成凭据
              </Button>
              {createKey.isError && (
                <p className="text-xs text-destructive">{settingsError(createKey.error)}</p>
              )}
            </form>
            {createdKey && (
              <Alert>
                <ShieldAlert aria-hidden="true" />
                <AlertTitle>请立即保存该 Key，它只显示一次</AlertTitle>
                <AlertDescription className="space-y-1">
                  <code className="block rounded bg-muted p-2 font-mono text-xs break-all">
                    {createdKey.key}
                  </code>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => void navigator.clipboard?.writeText(createdKey.key)}
                  >
                    <Copy aria-hidden="true" />
                    复制
                  </Button>
                </AlertDescription>
              </Alert>
            )}
            {keysQuery.isPending && <LoadingBlock rows={2} />}
            {keysQuery.isError && (
              <ErrorPanel error={keysQuery.error} onRetry={() => void keysQuery.refetch()} />
            )}
            {keysQuery.isSuccess && (
              <div className="space-y-1 text-xs">
                {keys.map((key) => (
                  <div
                    key={key.id}
                    className="flex flex-wrap items-center gap-2 rounded-md border px-2 py-1.5"
                  >
                    <Badge variant="outline">{key.kind}</Badge>
                    <span className="font-medium">{key.name || '未命名'}</span>
                    <span className="font-mono text-muted-foreground">{key.prefix}…</span>
                    {key.revoked_at ? (
                      <Badge variant="destructive">已吊销</Badge>
                    ) : (
                      <Badge variant="default">有效</Badge>
                    )}
                  </div>
                ))}
                {keys.length === 0 && <p className="text-muted-foreground">尚无凭据。</p>}
              </div>
            )}
          </CardContent>
        </Card>
      </div>

      <Card>
        <CardHeader>
          <CardTitle>3. 初始化示例</CardTitle>
          <CardDescription>
            授权前不建库、不生成身份、不联网；示例中禁止放服务端密钥。展示的 endpoint
            按当前访问地址，生产请使用项目配置的域名。
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-2">
          <pre className="overflow-x-auto rounded-lg bg-muted p-3 font-mono text-xs leading-5">
            {snippet}
          </pre>
          <p className="text-xs text-muted-foreground">
            浏览器 Web SDK 占位：P1 阶段交付；当前请使用 Flutter
            SDK。首条验证事件建议使用合法夹具结构，并确认不使用真实用户内容。
          </p>
        </CardContent>
      </Card>
    </div>
  )
}
