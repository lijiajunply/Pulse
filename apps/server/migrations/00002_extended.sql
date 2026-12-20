-- +goose Up
-- E/F 阶段增量模型：身份关联、可信事实去重、导出任务与保存分析补充索引。

ALTER TABLE person_identities ADD COLUMN id uuid NOT NULL DEFAULT gen_random_uuid();
ALTER TABLE person_identities ADD PRIMARY KEY (id);

CREATE TABLE identity_link_requests (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id     uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    request_id     uuid NOT NULL,
    kind           text NOT NULL CHECK (kind IN ('link','unlink')),
    subject_ref    text NOT NULL,
    anonymous_id   uuid NOT NULL,
    effective_at   timestamptz NOT NULL DEFAULT now(),
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, request_id),
    CONSTRAINT idreq_scope_fk FOREIGN KEY (application_id, project_id) REFERENCES applications(id, project_id) ON DELETE CASCADE,
    CONSTRAINT idreq_env_fk FOREIGN KEY (environment_id, project_id) REFERENCES environments(id, project_id) ON DELETE CASCADE
);
CREATE INDEX person_identities_lookup_idx ON person_identities(project_id, application_id, environment_id, anonymous_id, valid_from, valid_to);

-- 同一安装同一时刻最多一个有效账号关联区间（部分唯一索引）。
CREATE UNIQUE INDEX person_identities_one_open_idx
    ON person_identities(project_id, application_id, environment_id, anonymous_id)
    WHERE valid_to IS NULL;

CREATE TABLE trusted_facts (
    project_id     uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    fact_type      text NOT NULL,
    operation_id   uuid NOT NULL,
    event_id       uuid NOT NULL,
    subject_ref    text NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, application_id, environment_id, fact_type, operation_id),
    CONSTRAINT fact_scope_fk FOREIGN KEY (application_id, project_id) REFERENCES applications(id, project_id) ON DELETE CASCADE,
    CONSTRAINT fact_env_fk FOREIGN KEY (environment_id, project_id) REFERENCES environments(id, project_id) ON DELETE CASCADE
);
CREATE INDEX trusted_facts_subject_idx ON trusted_facts(project_id, environment_id, subject_ref);

CREATE TABLE exports (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id          uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    application_id      uuid,
    environment_id      uuid NOT NULL,
    kind                text NOT NULL CHECK (kind IN ('trends','funnels','retention','overview')),
    query               jsonb NOT NULL DEFAULT '{}'::jsonb,
    status              text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','ready','failed','expired','revoked')),
    filename            text NOT NULL DEFAULT '',
    payload             jsonb,
    row_count           bigint NOT NULL DEFAULT 0,
    download_token_hash text NOT NULL,
    expires_at          timestamptz,
    created_by          uuid REFERENCES accounts(id),
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    error_code          text,
    CONSTRAINT export_env_fk FOREIGN KEY (environment_id, project_id) REFERENCES environments(id, project_id) ON DELETE CASCADE
);
CREATE INDEX exports_project_time_idx ON exports(project_id, created_at DESC);
CREATE INDEX exports_status_idx ON exports(status, updated_at);

-- 看板模板版本引用与分析保存修订（补列）。
ALTER TABLE insights ADD COLUMN IF NOT EXISTS shared boolean NOT NULL DEFAULT false;
ALTER TABLE insights ADD COLUMN IF NOT EXISTS query_version integer NOT NULL DEFAULT 1;
ALTER TABLE dashboards ADD COLUMN IF NOT EXISTS config jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE dashboards ADD COLUMN IF NOT EXISTS updated_by uuid REFERENCES accounts(id);

-- +goose Down
ALTER TABLE dashboards DROP COLUMN IF EXISTS updated_by;
ALTER TABLE dashboards DROP COLUMN IF EXISTS config;
ALTER TABLE insights DROP COLUMN IF EXISTS query_version;
ALTER TABLE insights DROP COLUMN IF EXISTS shared;
DROP TABLE IF EXISTS exports;
DROP TABLE IF EXISTS trusted_facts;
DROP INDEX IF EXISTS person_identities_one_open_idx;
DROP INDEX IF EXISTS person_identities_lookup_idx;
DROP TABLE IF EXISTS identity_link_requests;
ALTER TABLE person_identities DROP CONSTRAINT IF EXISTS person_identities_pkey;
ALTER TABLE person_identities DROP COLUMN IF EXISTS id;
