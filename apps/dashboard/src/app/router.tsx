import { Navigate, createBrowserRouter, useLocation } from 'react-router'
import { AppShell } from '@/app/app-shell'
import { ProjectLayout } from '@/app/project-layout'
import { AlertsPage } from '@/pages/project/alerts-page'
import { CohortsPage } from '@/pages/project/cohorts-page'
import { ConfigPage } from '@/pages/project/config-page'
import { EventsPage } from '@/pages/project/events-page'
import { LivePage } from '@/pages/project/live-page'
import { OverviewPage } from '@/pages/project/overview-page'
import { PathsPage } from '@/pages/project/paths-page'
import { PerformancePage } from '@/pages/project/performance-page'
import { DashboardsPage } from '@/pages/project/dashboards-page'
import { FunnelsPage } from '@/pages/project/funnels-page'
import { InsightsPage } from '@/pages/project/insights-page'
import { RetentionPage } from '@/pages/project/retention-page'
import { QualityPage } from '@/pages/project/quality-page'
import { SettingsPage } from '@/pages/project/settings-page'
import { SetupPage } from '@/pages/project/setup-page'
import { VersionsPage } from '@/pages/project/versions-page'
import { HomePage } from '@/pages/home-page'
import { NotFoundPage } from '@/pages/not-found-page'

function ProjectIndexRedirect() {
  const location = useLocation()
  return <Navigate to={{ pathname: 'overview', search: location.search }} replace />
}

export const router = createBrowserRouter([
  {
    path: '/',
    element: <AppShell />,
    children: [
      { index: true, element: <HomePage /> },
      {
        path: 'p/:projectId',
        element: <ProjectLayout />,
        children: [
          { index: true, element: <ProjectIndexRedirect /> },
          { path: 'setup', element: <SetupPage /> },
          { path: 'overview', element: <OverviewPage /> },
          { path: 'live', element: <LivePage /> },
          { path: 'events', element: <EventsPage /> },
          { path: 'quality', element: <QualityPage /> },
          { path: 'config', element: <ConfigPage /> },
          { path: 'performance', element: <PerformancePage /> },
          { path: 'versions', element: <VersionsPage /> },
          { path: 'settings', element: <SettingsPage /> },
          { path: 'insights', element: <InsightsPage /> },
          { path: 'funnels', element: <FunnelsPage /> },
          { path: 'retention', element: <RetentionPage /> },
          { path: 'dashboards', element: <DashboardsPage /> },
          { path: 'paths', element: <PathsPage /> },
          { path: 'cohorts', element: <CohortsPage /> },
          { path: 'alerts', element: <AlertsPage /> },
          { path: '*', element: <NotFoundPage /> },
        ],
      },
      { path: '*', element: <NotFoundPage /> },
    ],
  },
])
