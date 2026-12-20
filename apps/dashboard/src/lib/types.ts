export interface Account {
  account_id: string
  email: string
  display_name: string
}

export interface Workspace {
  id: string
  name: string
  slug: string
  created_at: string
}

export interface Project {
  id: string
  workspace_id: string
  name: string
  slug: string
  template: 'general' | 'utility' | 'community'
  catalog_template: 'lumaris' | 'marketours'
  timezone: string
  identity_mode: 'anonymous' | 'verified'
  status: 'active' | 'disabled'
  created_at: string
  updated_at: string
}

export interface Environment {
  id: string
  project_id: string
  name: string
  slug: string
  is_default: boolean
  created_at: string
}

export interface Application {
  id: string
  project_id: string
  name: string
  slug: string
  platform: string
  created_at: string
}

export interface ApiKey {
  id: string
  project_id: string
  application_id: string
  environment_id: string
  kind: 'client' | 'server'
  prefix: string
  name: string
  expires_at?: string
  revoked_at?: string
  created_at: string
  key?: string
}

export interface ProjectMember {
  project_id: string
  account_id: string
  role: 'project_admin' | 'developer' | 'analyst' | 'viewer'
  created_at: string
}

export interface PropertyDef {
  type: string
  enum_ref?: string
  ref?: string
  min?: number
  max?: number
  max_length?: number
}

export interface EventDefinition {
  id: string
  project_id: string
  event_name: string
  event_version: number
  event_type: string
  description: string
  trigger_note: string
  sources: string[]
  required_properties: string[]
  properties: Record<string, PropertyDef>
  required_when: Array<{ when: { property: string; equals: unknown }; required: string[] }>
  foreground: boolean
  subject_ref_required: boolean
  status: 'draft' | 'published' | 'disabled' | 'retired'
  created_at: string
  published_at?: string
}

export interface ConfigEvent {
  enabled: boolean
  sample_rate: number
}

export interface ConfigSnapshot {
  revision: number
  enabled: boolean
  ttl_seconds: number
  flush_interval_seconds: number
  batch_size: number
  events: Record<string, ConfigEvent>
}

export interface ConfigDraft {
  project_id: string
  application_id: string
  environment_id: string
  revision: number
  snapshot: ConfigSnapshot
  etag: string
}

export interface ConfigVersion {
  id: string
  revision: number
  parent_revision?: number
  snapshot: ConfigSnapshot
  schema_digest: string
  effective_at: string
  created_at: string
}

export interface OverviewResponse {
  data: {
    active: {
      dau: number
      wau: number
      mau: number
      new_installs: number
      series: Array<{ date: string; active: number }>
    }
    features: Array<{
      event: string
      count: number
      installations: number
      success: number
      failed: number
      sample_size: number
    }>
    versions: Array<{ version: string; installations: number; share: number }>
    platforms: Array<{ platform: string; installations: number }>
    quality: QualitySummary
    performance: { samples: number; p50_ms: number | null; p95_ms: number | null }
  }
  as_of: string
  timezone: string
  sample_size: number
  warnings: string[]
  aggregation?: Record<string, unknown>
}

export interface QualitySummary {
  input: number
  accepted: number
  duplicated: number
  rejected: number
  duplicate_rate: number
  rejection_rate: number
  reasons: Array<{ reason: string; field: string; count: number }>
}

export interface QualityResponse {
  data: {
    receive: QualitySummary
    latency_ms: { samples: number; avg_ms: number | null; p95_ms: number | null }
    data_age_seconds: number | null
  }
  as_of: string
  timezone: string
  sample_size: number
  warnings: string[]
  aggregation?: Record<string, unknown>
}

export interface LiveEvent {
  event_id: string
  event: string
  type: string
  version: number
  source: string
  occurred_at: string
  received_at: string
  latency_ms: number
  platform?: string
  app_version?: string
  result?: string
  duration_ms?: number | null
  properties: Record<string, unknown>
}

export interface PerformanceResponse {
  data: {
    summary: { samples: number; p50_ms: number | null; p95_ms: number | null }
    groups: Array<{
      event: string
      platform: string
      version: string
      result: string
      samples: number
      p50_ms: number | null
      p95_ms: number | null
    }>
  }
  as_of: string
  timezone: string
  sample_size: number
  warnings: string[]
}

export interface VersionsResponse {
  data: {
    versions: Array<{ version: string; installations: number; share: number }>
    active_installations: number
  }
  as_of: string
  timezone: string
  sample_size: number
  warnings: string[]
}

export interface Usage {
  event_count: number
  installation_count: number
  batch_count: number
}

export interface AuditLog {
  id: number
  project_id?: string
  actor_account_id?: string
  action: string
  target_type: string
  target_id: string
  environment_id?: string
  result: string
  metadata: Record<string, unknown>
  created_at: string
}

export interface DeletionRequest {
  id: string
  application_id: string
  environment_id: string
  stage: string
  requested_at: string
  verified_at?: string
  completed_at?: string
  updated_at: string
  last_error?: string
}

export interface ListResponse<T> {
  data: T[]
  next_cursor?: string
}

export interface DataResponse<T> {
  data: T
}

export interface TrendPoint {
  bucket: string
  dimensions: Record<string, string>
  value: number | null
}

export interface TrendResponse {
  data: {
    event: string
    aggregation: string
    interval: string
    breakdown: string[]
    points: TrendPoint[]
    series: Array<{
      dimensions: Record<string, string>
      points: Array<{ bucket: string; value: number | null }>
    }>
  }
  as_of: string
  timezone: string
  sample_size: number
  warnings: string[]
}

export interface FunnelStepResult {
  index: number
  event: string
  label: string
  entries: number
  converted: number
  conversion_from_start: number
  conversion_from_previous: number
  dropoff: number
  median_seconds_from_previous: number | null
  median_seconds_from_start: number | null
}

export interface FunnelResponse {
  data: {
    steps: FunnelStepResult[]
    unit: string
    window_seconds: number
    strict: boolean
    first_entry: boolean
    denominator: number
    entries: number
    immature_entries: number
    mature_entries: number
  }
  as_of: string
  timezone: string
  sample_size: number
  warnings: string[]
}

export interface RetentionResponse {
  data: {
    period: string
    unit: string
    start_event: string
    return_event: string
    offsets: number[]
    cohorts: Array<{
      cohort_date: string
      cohort_size: number
      retention: Record<string, { returned: number | null; rate: number | null; matured: boolean }>
    }>
    summary: Array<{
      offset: number
      returned: number
      cohort_size: number
      matured_cohorts: number
      rate: number
    }>
    mature_cohorts: number
    immature_cohorts: number
  }
  as_of: string
  timezone: string
  sample_size: number
  warnings: string[]
}

export interface SavedInsight {
  id: string
  project_id: string
  name: string
  kind: 'trend' | 'breakdown' | 'funnel' | 'retention' | 'path'
  query: Record<string, unknown>
  version: number
  query_version: number
  shared: boolean
  created_at: string
  updated_at: string
}

export interface ExportJob {
  id: string
  project_id: string
  environment_id: string
  application_id?: string
  kind: string
  status: 'pending' | 'running' | 'ready' | 'failed' | 'expired' | 'revoked'
  filename?: string
  row_count?: number
  expires_at?: string
  created_at: string
  updated_at: string
  error_code?: string
}

export interface PathResponse {
  data: {
    paths: Array<{ steps: string[]; count: number; share: number; merged_to_other: boolean }>
    sessions: number
    depth: number
    events: string[]
    min_support: number
    max_depth: number
    low_frequency_merged: number
    last_observation_note: string
  }
  as_of: string
  timezone: string
  sample_size: number
  warnings: string[]
}

export interface Cohort {
  id: string
  project_id: string
  environment_id?: string
  application_id?: string
  name: string
  version: number
  definition: Record<string, unknown>
  created_at: string
  updated_at: string
}

export interface CohortEvaluation {
  data: {
    cohort_id: string
    name: string
    version: number
    size: number
    unit: string
    event: string
    min_count: number
    evaluated_at: string
    deletion_note: string
  }
  as_of: string
  timezone: string
  sample_size: number
  warnings: string[]
}

export interface AlertState {
  rule_id: string
  consecutive_bad: number
  consecutive_good: number
  status: 'unknown' | 'ok' | 'firing' | 'cooldown' | 'recovered'
  last_alert_at?: string
  last_window_start?: string
  last_evaluated_at?: string
  last_observed?: number
  last_sample?: number
}

export interface AlertRule {
  id: string
  project_id: string
  environment_id?: string
  name: string
  rule_type: 'rejection_rate' | 'aggregation_lag' | 'storage_usage'
  threshold: number
  windows: number
  cooldown_minutes: number
  enabled: boolean
  created_at: string
  updated_at: string
  state?: AlertState
}

export interface AlertEvent {
  id: number
  rule_id: string
  project_id: string
  event_type: 'triggered' | 'recovered'
  metric: string
  observed: number
  threshold: number
  sample: number
  window_start: string
  window_end: string
  created_at: string
}

export interface CapacityResponse {
  data: {
    event_count: number
    events_30d: number
    estimated_event_bytes: number
    database_bytes: number
    index_bytes: number
    wal_bytes: number
    queue_depth: number
    oldest_pending_seconds: number
    ingest_latency_p95_ms: number | null
    event_duration_p95_ms: number | null
    connections: Record<string, number>
    cost: {
      unit: string
      configured_usd: number
      estimated_usd: number
      basis: string
    }
    measured_at: string
  }
  warnings: string[]
}

export interface Dashboard {
  id: string
  project_id: string
  name: string
  template?: string
  config: Record<string, unknown>
  created_at: string
  updated_at: string
}

export interface DashboardWidget {
  id: string
  dashboard_id: string
  insight_id?: string
  kind: string
  title: string
  position: number
  size: 'small' | 'medium' | 'large' | 'full'
  config: Record<string, unknown>
}
