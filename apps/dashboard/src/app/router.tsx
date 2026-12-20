import { createBrowserRouter } from 'react-router'
import { AppShell } from '@/app/app-shell'
import { HomePage } from '@/pages/home-page'
import { NotFoundPage } from '@/pages/not-found-page'
import { ProjectPlaceholderPage } from '@/pages/project-placeholder-page'

export const router = createBrowserRouter([
  {
    path: '/',
    element: <AppShell />,
    children: [
      { index: true, element: <HomePage /> },
      { path: 'p/:projectId', element: <ProjectPlaceholderPage /> },
      { path: '*', element: <NotFoundPage /> },
    ],
  },
])
