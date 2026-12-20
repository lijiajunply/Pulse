# Pulse Dashboard

Pulse 管理后台：React + TypeScript + Vite + Tailwind CSS + shadcn/ui + TanStack Query/Table + ECharts。

## 开发

在仓库根目录运行（使用 pnpm workspace）：

```bash
pnpm install            # 安装依赖（首次）
pnpm dashboard:dev      # 启动开发服务器 http://localhost:5173
pnpm dashboard:build    # 类型检查并构建到 dist/
pnpm dashboard:preview  # 预览构建产物 http://localhost:4173
pnpm dashboard:typecheck
pnpm dashboard:lint     # oxlint
pnpm dashboard:format   # prettier
pnpm dashboard:format:check
```

也可以进入 `apps/dashboard` 直接运行 `pnpm dev` 等脚本。

## 环境变量

复制 `.env.example` 为 `.env.local`（已 gitignore）：

| 变量                    | 默认值                  | 说明                                      |
| ----------------------- | ----------------------- | ----------------------------------------- |
| `VITE_API_BASE_URL`     | `/api/v1`               | 管理 API 基地址，供 `src/lib/api.ts` 使用 |
| `VITE_API_PROXY_TARGET` | `http://127.0.0.1:8080` | Vite 开发服务器代理目标（仅开发环境）     |

开发代理转发 `/api`、`/v1`、`/healthz`、`/readyz` 到本地 Go API，开发时无需处理跨域。

## 目录结构

```
src/
  app/
    router.tsx         路由定义（/、/p/:projectId、404）
    app-shell.tsx      顶栏与页面外壳
  components/
    ui/                shadcn/ui 组件（由 CLI 生成）
    theme-toggle.tsx   浅色/深色切换
  lib/
    api.ts             管理 API 请求封装（ApiError、查询参数）
    health.ts          /readyz 探测
    query-client.ts    TanStack Query 默认配置
    utils.ts           shadcn/ui cn 工具
  pages/
    home-page.tsx      基础配置与连通性检查页
    project-placeholder-page.tsx
    not-found-page.tsx
  main.tsx             ThemeProvider / QueryClientProvider / TooltipProvider / Toaster
  index.css            Tailwind CSS 4 与 shadcn/ui 主题变量
```

## 添加 shadcn/ui 组件

```bash
pnpm dlx shadcn@latest add <component>
```

如果终端配置了 HTTP 代理导致 registry 请求失败，可临时取消代理变量后执行：

```bash
env -u http_proxy -u https_proxy -u all_proxy pnpm dlx shadcn@latest add <component>
```
