-- +goose Up
-- Pulse 通用产品分析平台 v1 初始数据模型。
-- 所有业务时间以 timestamptz 按 UTC 存储；范围由 project_id + environment_id 限定。

CREATE TABLE workspaces (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name        text NOT NULL,
    slug        text NOT NULL UNIQUE,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE accounts (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email        text NOT NULL UNIQUE,
    display_name text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE workspace_members (
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    account_id   uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    role         text NOT NULL CHECK (role IN ('owner','admin','member')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, account_id)
);

CREATE TABLE projects (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id      uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name              text NOT NULL,
    slug              text NOT NULL,
    template          text NOT NULL DEFAULT 'general' CHECK (template IN ('general','utility','community')),
    catalog_template  text NOT NULL DEFAULT 'lumaris' CHECK (catalog_template IN ('lumaris','marketours')),
    timezone          text NOT NULL DEFAULT 'Asia/Shanghai',
    identity_mode     text NOT NULL DEFAULT 'anonymous' CHECK (identity_mode IN ('anonymous','verified')),
    status            text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, slug),
    UNIQUE (id, workspace_id)
);

CREATE TABLE project_members (
    project_id  uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    role        text NOT NULL CHECK (role IN ('project_admin','developer','analyst','viewer')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, account_id)
);

CREATE TABLE applications (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id  uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name        text NOT NULL,
    slug        text NOT NULL,
    platform    text NOT NULL CHECK (platform IN ('flutter','ios','android','web','api','other')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, slug),
    UNIQUE (id, project_id)
);

CREATE TABLE environments (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id  uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name        text NOT NULL,
    slug        text NOT NULL,
    is_default  boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, slug),
    UNIQUE (id, project_id)
);

-- 组合外键保证应用与环境只能绑定到同一项目。
CREATE TABLE application_environments (
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    project_id     uuid NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (application_id, environment_id),
    CONSTRAINT ae_app_project_fk FOREIGN KEY (application_id, project_id) REFERENCES applications(id, project_id) ON DELETE CASCADE,
    CONSTRAINT ae_env_project_fk FOREIGN KEY (environment_id, project_id) REFERENCES environments(id, project_id) ON DELETE CASCADE
);

CREATE TABLE api_keys (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id     uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    kind           text NOT NULL CHECK (kind IN ('client','server')),
    prefix         text NOT NULL,
    key_hash       text NOT NULL UNIQUE,
    name           text NOT NULL DEFAULT '',
    expires_at     timestamptz,
    revoked_at     timestamptz,
    created_by     uuid REFERENCES accounts(id),
    created_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT key_scope_fk FOREIGN KEY (application_id, project_id) REFERENCES applications(id, project_id) ON DELETE CASCADE,
    CONSTRAINT key_env_fk FOREIGN KEY (environment_id, project_id) REFERENCES environments(id, project_id) ON DELETE CASCADE,
    CONSTRAINT key_app_env_fk FOREIGN KEY (application_id, environment_id) REFERENCES application_environments(application_id, environment_id) ON DELETE CASCADE
);
CREATE INDEX api_keys_prefix_idx ON api_keys(prefix);
CREATE INDEX api_keys_scope_idx ON api_keys(project_id, environment_id);

CREATE TABLE event_definitions (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id          uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    event_name          text NOT NULL CHECK (event_name ~ '^[a-z][a-z0-9_]{0,63}$'),
    event_version       integer NOT NULL CHECK (event_version > 0),
    event_type          text NOT NULL CHECK (event_type IN ('lifecycle','page','track','exposure','performance','error')),
    description         text NOT NULL DEFAULT '',
    trigger_note        text NOT NULL DEFAULT '',
    sources             jsonb NOT NULL DEFAULT '["client"]'::jsonb,
    required_properties  jsonb NOT NULL DEFAULT '[]'::jsonb,
    properties          jsonb NOT NULL DEFAULT '{}'::jsonb,
    required_when       jsonb NOT NULL DEFAULT '[]'::jsonb,
    foreground          boolean NOT NULL DEFAULT true,
    subject_ref_required boolean NOT NULL DEFAULT false,
    status              text NOT NULL DEFAULT 'published' CHECK (status IN ('draft','published','disabled','retired')),
    created_at          timestamptz NOT NULL DEFAULT now(),
    published_at        timestamptz,
    UNIQUE (project_id, event_name, event_version)
);
CREATE INDEX event_definitions_project_idx ON event_definitions(project_id, status);

CREATE TABLE property_definitions (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id    uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    event_name    text NOT NULL,
    event_version integer NOT NULL,
    name          text NOT NULL,
    type          text NOT NULL,
    enum_ref      text,
    required      boolean NOT NULL DEFAULT false,
    constraints   jsonb NOT NULL DEFAULT '{}'::jsonb,
    description   text NOT NULL DEFAULT '',
    UNIQUE (project_id, event_name, event_version, name),
    FOREIGN KEY (project_id, event_name, event_version)
        REFERENCES event_definitions(project_id, event_name, event_version) ON DELETE CASCADE
);

CREATE TABLE config_drafts (
    project_id     uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    revision       integer NOT NULL DEFAULT 0 CHECK (revision >= 0),
    snapshot       jsonb NOT NULL DEFAULT '{}'::jsonb,
    updated_by     uuid REFERENCES accounts(id),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, application_id, environment_id),
    CONSTRAINT draft_scope_fk FOREIGN KEY (application_id, project_id) REFERENCES applications(id, project_id) ON DELETE CASCADE,
    CONSTRAINT draft_env_fk FOREIGN KEY (environment_id, project_id) REFERENCES environments(id, project_id) ON DELETE CASCADE
);

CREATE TABLE config_versions (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id      uuid NOT NULL,
    application_id  uuid NOT NULL,
    environment_id  uuid NOT NULL,
    revision        integer NOT NULL CHECK (revision > 0),
    parent_revision integer,
    snapshot        jsonb NOT NULL,
    schema_digest   text NOT NULL,
    effective_at    timestamptz NOT NULL DEFAULT now(),
    author_account_id uuid REFERENCES accounts(id),
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, application_id, environment_id, revision),
    CONSTRAINT cv_scope_fk FOREIGN KEY (application_id, project_id) REFERENCES applications(id, project_id) ON DELETE CASCADE,
    CONSTRAINT cv_env_fk FOREIGN KEY (environment_id, project_id) REFERENCES environments(id, project_id) ON DELETE CASCADE
);

CREATE TABLE installations (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id           uuid NOT NULL,
    application_id       uuid NOT NULL,
    environment_id       uuid NOT NULL,
    anonymous_id         uuid NOT NULL,
    delete_token_hash    text NOT NULL,
    status               text NOT NULL DEFAULT 'active' CHECK (status IN ('active','pending_deletion','deleted')),
    first_seen_at        timestamptz NOT NULL DEFAULT now(),
    last_seen_at         timestamptz NOT NULL DEFAULT now(),
    created_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, application_id, environment_id, anonymous_id),
    CONSTRAINT inst_scope_fk FOREIGN KEY (application_id, project_id) REFERENCES applications(id, project_id) ON DELETE CASCADE,
    CONSTRAINT inst_env_fk FOREIGN KEY (environment_id, project_id) REFERENCES environments(id, project_id) ON DELETE CASCADE
);

-- P1 身份关联表保留结构，默认项目不启用。
CREATE TABLE persons (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    environment_id uuid NOT NULL,
    subject_ref    text NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, environment_id, subject_ref),
    CONSTRAINT person_env_fk FOREIGN KEY (environment_id, project_id) REFERENCES environments(id, project_id) ON DELETE CASCADE
);

CREATE TABLE person_identities (
    person_id      uuid NOT NULL REFERENCES persons(id) ON DELETE CASCADE,
    project_id     uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    anonymous_id   uuid NOT NULL,
    valid_from     timestamptz NOT NULL,
    valid_to       timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, application_id, environment_id, anonymous_id, valid_from)
);

CREATE TABLE events (
    internal_id    bigserial,
    occurred_at    timestamptz NOT NULL,
    project_id     uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    source         text NOT NULL CHECK (source IN ('client','server')),
    event_id       uuid NOT NULL,
    event_name     text NOT NULL,
    event_version  integer NOT NULL,
    event_type     text NOT NULL,
    received_at    timestamptz NOT NULL DEFAULT now(),
    anonymous_id   uuid,
    subject_ref    text,
    session_id     uuid,
    sequence       bigint,
    app_version    text,
    app_build      text,
    platform       text,
    sdk_name       text,
    sdk_version    text,
    config_version integer,
    properties     jsonb NOT NULL DEFAULT '{}'::jsonb,
    context        jsonb NOT NULL DEFAULT '{}'::jsonb,
    digest         text NOT NULL,
    result         text,
    duration_ms    integer,
    PRIMARY KEY (occurred_at, internal_id),
    CONSTRAINT events_scope_fk FOREIGN KEY (application_id, project_id) REFERENCES applications(id, project_id),
    CONSTRAINT events_env_fk FOREIGN KEY (environment_id, project_id) REFERENCES environments(id, project_id),
    CHECK (anonymous_id IS NOT NULL OR subject_ref IS NOT NULL)
) PARTITION BY RANGE (occurred_at);
CREATE INDEX events_scope_time_idx ON events(project_id, environment_id, occurred_at);
CREATE INDEX events_scope_name_time_idx ON events(project_id, environment_id, event_name, occurred_at);
CREATE INDEX events_scope_anon_time_idx ON events(project_id, environment_id, anonymous_id, occurred_at);
CREATE INDEX events_scope_session_seq_idx ON events(project_id, environment_id, session_id, sequence);
CREATE INDEX events_scope_subject_idx ON events(project_id, environment_id, subject_ref);
CREATE TABLE events_default PARTITION OF events DEFAULT;

CREATE TABLE event_dedup (
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    event_id       uuid NOT NULL,
    digest         text NOT NULL,
    expires_at     timestamptz NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, application_id, environment_id, event_id),
    CONSTRAINT dedup_scope_fk FOREIGN KEY (application_id, project_id) REFERENCES applications(id, project_id) ON DELETE CASCADE,
    CONSTRAINT dedup_env_fk FOREIGN KEY (environment_id, project_id) REFERENCES environments(id, project_id) ON DELETE CASCADE
);
CREATE INDEX event_dedup_expires_idx ON event_dedup(expires_at);

CREATE TABLE sessions (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id     uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    anonymous_id   uuid NOT NULL,
    session_id     uuid NOT NULL,
    started_at     timestamptz NOT NULL,
    last_activity_at timestamptz NOT NULL,
    ended_at       timestamptz,
    entry_source   text,
    last_screen    text,
    foreground_duration_ms bigint NOT NULL DEFAULT 0,
    valid          boolean NOT NULL DEFAULT true,
    UNIQUE (project_id, application_id, environment_id, session_id),
    CONSTRAINT sess_scope_fk FOREIGN KEY (application_id, project_id) REFERENCES applications(id, project_id) ON DELETE CASCADE,
    CONSTRAINT sess_env_fk FOREIGN KEY (environment_id, project_id) REFERENCES environments(id, project_id) ON DELETE CASCADE
);

CREATE TABLE dirty_windows (
    id             bigserial PRIMARY KEY,
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    stat_date      date NOT NULL,
    task_type      text NOT NULL,
    subject_key    text NOT NULL DEFAULT '',
    generation     bigint NOT NULL DEFAULT 1,
    status         text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','leased','done','failed')),
    lease_until    timestamptz,
    last_error_code text,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, application_id, environment_id, stat_date, task_type, subject_key)
);
CREATE INDEX dirty_windows_claim_idx ON dirty_windows(status, stat_date, id);

CREATE TABLE job_runs (
    id          bigserial PRIMARY KEY,
    job_type    text NOT NULL,
    project_id  uuid,
    status      text NOT NULL,
    generation  bigint,
    started_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    error_code  text
);

CREATE TABLE daily_active (
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    stat_date      date NOT NULL,
    anonymous_id   uuid NOT NULL,
    platform       text NOT NULL DEFAULT '',
    app_version    text NOT NULL DEFAULT '',
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, application_id, environment_id, stat_date, anonymous_id)
);
CREATE INDEX daily_active_scope_date_idx ON daily_active(project_id, environment_id, stat_date);

CREATE TABLE daily_events (
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    stat_date      date NOT NULL,
    event_name     text NOT NULL,
    dimension      text NOT NULL DEFAULT 'all',
    count          bigint NOT NULL DEFAULT 0,
    unique_installs bigint NOT NULL DEFAULT 0,
    success_count  bigint NOT NULL DEFAULT 0,
    failed_count   bigint NOT NULL DEFAULT 0,
    sample_size    bigint NOT NULL DEFAULT 0,
    definition_version integer NOT NULL DEFAULT 1,
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, application_id, environment_id, stat_date, event_name, dimension)
);

CREATE TABLE daily_performance (
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    stat_date      date NOT NULL,
    event_name     text NOT NULL,
    platform       text NOT NULL DEFAULT '',
    app_version    text NOT NULL DEFAULT '',
    duration_ms    integer NOT NULL,
    result         text NOT NULL DEFAULT '',
    sample_size    bigint NOT NULL DEFAULT 1,
    PRIMARY KEY (project_id, application_id, environment_id, stat_date, event_name, platform, app_version, duration_ms, result)
);

CREATE TABLE daily_features (
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    stat_date      date NOT NULL,
    feature        text NOT NULL,
    event_name     text NOT NULL,
    installations  bigint NOT NULL DEFAULT 0,
    sample_size    bigint NOT NULL DEFAULT 0,
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, application_id, environment_id, stat_date, feature, event_name)
);

CREATE TABLE retention_cohorts (
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    cohort_date    date NOT NULL,
    day_n          integer NOT NULL,
    cohort_size    bigint NOT NULL,
    returned       bigint NOT NULL,
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, application_id, environment_id, cohort_date, day_n)
);

CREATE TABLE aggregation_watermarks (
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    task_type      text NOT NULL,
    last_stat_date date NOT NULL,
    last_run_at    timestamptz NOT NULL DEFAULT now(),
    definition_version integer NOT NULL DEFAULT 1,
    PRIMARY KEY (project_id, application_id, environment_id, task_type)
);

CREATE TABLE quality_daily (
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    stat_date      date NOT NULL,
    reason         text NOT NULL,
    field          text NOT NULL DEFAULT '',
    count          bigint NOT NULL DEFAULT 0,
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, application_id, environment_id, stat_date, reason, field)
);

CREATE TABLE ingest_batches (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    source         text NOT NULL,
    input_count    integer NOT NULL DEFAULT 0,
    accepted       integer NOT NULL DEFAULT 0,
    duplicated     integer NOT NULL DEFAULT 0,
    rejected       integer NOT NULL DEFAULT 0,
    received_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ingest_batches_scope_time_idx ON ingest_batches(project_id, environment_id, received_at DESC);

CREATE TABLE audit_logs (
    id             bigserial PRIMARY KEY,
    workspace_id   uuid,
    project_id     uuid,
    actor_account_id uuid,
    action         text NOT NULL,
    target_type    text NOT NULL DEFAULT '',
    target_id      text NOT NULL DEFAULT '',
    environment_id uuid,
    result         text NOT NULL CHECK (result IN ('success','denied')),
    metadata       jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_logs_project_time_idx ON audit_logs(project_id, created_at DESC);

CREATE TABLE deletion_requests (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id           uuid NOT NULL,
    application_id       uuid NOT NULL,
    environment_id       uuid NOT NULL,
    anonymous_id         uuid,
    subject_ref          text,
    status               text NOT NULL CHECK (status IN ('requested','verified','blocked','purging','recomputing','completed','failed')),
    receipt_hash         text NOT NULL UNIQUE,
    delete_token_hash    text,
    delete_token_cipher  text,
    requested_at         timestamptz NOT NULL DEFAULT now(),
    verified_at          timestamptz,
    completed_at         timestamptz,
    updated_at           timestamptz NOT NULL DEFAULT now(),
    last_error           text,
    CONSTRAINT del_scope_fk FOREIGN KEY (application_id, project_id) REFERENCES applications(id, project_id) ON DELETE CASCADE,
    CONSTRAINT del_env_fk FOREIGN KEY (environment_id, project_id) REFERENCES environments(id, project_id) ON DELETE CASCADE
);
CREATE INDEX deletion_requests_status_idx ON deletion_requests(status, updated_at);
CREATE INDEX deletion_requests_subject_idx ON deletion_requests(project_id, environment_id, anonymous_id);

CREATE TABLE metric_definitions (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    metric_key     text NOT NULL,
    version        integer NOT NULL DEFAULT 1,
    definition     jsonb NOT NULL,
    effective_from timestamptz NOT NULL DEFAULT now(),
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, metric_key, version)
);

CREATE TABLE insights (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name           text NOT NULL,
    kind           text NOT NULL CHECK (kind IN ('trend','breakdown','funnel','retention','path')),
    query          jsonb NOT NULL,
    version        integer NOT NULL DEFAULT 1,
    created_by     uuid REFERENCES accounts(id),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE dashboards (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name           text NOT NULL,
    template       text,
    created_by     uuid REFERENCES accounts(id),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE dashboard_widgets (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    dashboard_id uuid NOT NULL REFERENCES dashboards(id) ON DELETE CASCADE,
    insight_id   uuid REFERENCES insights(id) ON DELETE SET NULL,
    kind         text NOT NULL,
    title        text NOT NULL DEFAULT '',
    position     integer NOT NULL DEFAULT 0,
    size         text NOT NULL DEFAULT 'medium',
    config       jsonb NOT NULL DEFAULT '{}'::jsonb
);

CREATE TABLE alert_rules (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id  uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    rule_type   text NOT NULL,
    threshold   double precision NOT NULL,
    windows     integer NOT NULL DEFAULT 2,
    cooldown_minutes integer NOT NULL DEFAULT 30,
    enabled     boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS alert_rules;
DROP TABLE IF EXISTS dashboard_widgets;
DROP TABLE IF EXISTS dashboards;
DROP TABLE IF EXISTS insights;
DROP TABLE IF EXISTS metric_definitions;
DROP TABLE IF EXISTS deletion_requests;
DROP TABLE IF EXISTS ingest_batches;
DROP TABLE IF EXISTS audit_logs;
DROP TABLE IF EXISTS quality_daily;
DROP TABLE IF EXISTS aggregation_watermarks;
DROP TABLE IF EXISTS retention_cohorts;
DROP TABLE IF EXISTS daily_features;
DROP TABLE IF EXISTS daily_performance;
DROP TABLE IF EXISTS daily_events;
DROP TABLE IF EXISTS daily_active;
DROP TABLE IF EXISTS job_runs;
DROP TABLE IF EXISTS dirty_windows;
DROP TABLE IF EXISTS sessions;
DROP TABLE IF EXISTS event_dedup;
DROP TABLE IF EXISTS events_default;
DROP TABLE IF EXISTS events;
DROP TABLE IF EXISTS person_identities;
DROP TABLE IF EXISTS persons;
DROP TABLE IF EXISTS installations;
DROP TABLE IF EXISTS config_versions;
DROP TABLE IF EXISTS config_drafts;
DROP TABLE IF EXISTS property_definitions;
DROP TABLE IF EXISTS event_definitions;
DROP TABLE IF EXISTS api_keys;
DROP TABLE IF EXISTS application_environments;
DROP TABLE IF EXISTS environments;
DROP TABLE IF EXISTS applications;
DROP TABLE IF EXISTS project_members;
DROP TABLE IF EXISTS projects;
DROP TABLE IF EXISTS workspace_members;
DROP TABLE IF EXISTS accounts;
DROP TABLE IF EXISTS workspaces;
