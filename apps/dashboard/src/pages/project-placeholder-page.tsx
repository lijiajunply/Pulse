import { ArrowLeft } from 'lucide-react'
import { Link, useParams } from 'react-router'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'

export function ProjectPlaceholderPage() {
  const { projectId } = useParams<{ projectId: string }>()

  return (
    <Card className="max-w-xl">
      <CardHeader>
        <CardTitle>项目路由已预留</CardTitle>
        <CardDescription>项目 ID：{projectId}</CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <p className="text-sm leading-6 text-muted-foreground">
          /p/:projectId 下的管理页面（setup、overview、live、events、quality、config
          等）尚未实现，后续按设计文档逐批接入。
        </p>
        <Button asChild variant="outline" size="sm">
          <Link to="/">
            <ArrowLeft aria-hidden="true" />
            返回首页
          </Link>
        </Button>
      </CardContent>
    </Card>
  )
}
