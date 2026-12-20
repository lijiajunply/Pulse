import { Link } from 'react-router'
import { Button } from '@/components/ui/button'

export function NotFoundPage() {
  return (
    <div className="flex min-h-[50vh] flex-col items-start justify-center gap-4">
      <p className="font-mono text-xs text-muted-foreground">404</p>
      <h1 className="font-heading text-2xl font-semibold">页面不存在</h1>
      <p className="text-sm text-muted-foreground">请检查地址，或返回工作空间首页。</p>
      <Button asChild variant="outline" size="sm">
        <Link to="/">返回首页</Link>
      </Button>
    </div>
  )
}
