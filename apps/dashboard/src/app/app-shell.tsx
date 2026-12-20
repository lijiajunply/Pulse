import { Activity, LogOut } from 'lucide-react'
import { Link, Outlet } from 'react-router'
import { ThemeToggle } from '@/components/theme-toggle'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { useLogout, useSession } from '@/lib/auth'

export function AppShell() {
  const session = useSession()
  const logout = useLogout()
  const account = session.data?.data

  return (
    <div className="min-h-svh bg-background text-foreground">
      <header className="sticky top-0 z-20 border-b bg-background/85 backdrop-blur">
        <div className="mx-auto flex h-14 w-full max-w-7xl items-center justify-between gap-4 px-4 sm:px-6">
          <Link
            to="/"
            className="flex items-center gap-2 rounded-md outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <span className="flex size-7 items-center justify-center rounded-md bg-primary text-primary-foreground">
              <Activity className="size-4" aria-hidden="true" />
            </span>
            <span className="font-heading text-sm font-semibold tracking-tight">Pulse</span>
            <span className="hidden text-xs text-muted-foreground sm:inline">通用产品分析平台</span>
          </Link>
          <div className="flex items-center gap-2">
            {account ? (
              <>
                <Badge variant="outline" className="hidden sm:inline-flex">
                  {account.email}
                </Badge>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label="退出登录"
                  disabled={logout.isPending}
                  onClick={() => logout.mutate()}
                >
                  <LogOut aria-hidden="true" />
                </Button>
              </>
            ) : (
              <Badge variant="outline">未登录</Badge>
            )}
            <ThemeToggle />
          </div>
        </div>
      </header>
      <main className="mx-auto w-full max-w-7xl px-4 py-8 sm:px-6">
        <Outlet />
      </main>
    </div>
  )
}
