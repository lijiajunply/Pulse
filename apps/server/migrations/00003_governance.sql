-- +goose Up
-- G 阶段：分群、告警状态/事件、恢复闸门与看板布局补充。

CREATE TABLE cohorts (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id     uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    environment_id uuid,
    application_id uuid,
    name           text NOT NULL,
    version        integer NOT NULL DEFAULT 1,
    definition     jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_by     uuid REFERENCES accounts(id),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT cohort_env_fk FOREIGN KEY (environment_id, project_id) REFERENCES environments(id, project_id) ON DELETE CASCADE,
    CONSTRAINT cohort_app_fk FOREIGN KEY (application_id, project_id) REFERENCES applications(id, project_id) ON DELETE CASCADE
);
CREATE INDEX cohorts_project_idx ON cohorts(project_id, updated_at DESC);

ALTER TABLE alert_rules
    ADD COLUMN IF NOT EXISTS name text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS environment_id uuid,
    ADD COLUMN IF NOT EXISTS updated_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE alert_rules
    ADD CONSTRAINT alert_rules_environment_fk FOREIGN KEY (environment_id, project_id)
        REFERENCES environments(id, project_id) ON DELETE CASCADE;

CREATE TABLE alert_states (
    rule_id          uuid PRIMARY KEY REFERENCES alert_rules(id) ON DELETE CASCADE,
    consecutive_bad  integer NOT NULL DEFAULT 0,
    consecutive_good integer NOT NULL DEFAULT 0,
    status           text NOT NULL DEFAULT 'unknown' CHECK (status IN ('unknown','ok','firing','cooldown','recovered')),
    last_alert_at    timestamptz,
    last_window_start timestamptz,
    last_evaluated_at timestamptz,
    last_observed    double precision,
    last_sample      bigint,
    updated_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE alert_events (
    id          bigserial PRIMARY KEY,
    rule_id     uuid NOT NULL REFERENCES alert_rules(id) ON DELETE CASCADE,
    project_id  uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    event_type  text NOT NULL CHECK (event_type IN ('triggered','recovered')),
    metric      text NOT NULL,
    observed    double precision NOT NULL DEFAULT 0,
    threshold   double precision NOT NULL DEFAULT 0,
    sample      bigint NOT NULL DEFAULT 0,
    window_start timestamptz NOT NULL,
    window_end   timestamptz NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX alert_events_project_time_idx ON alert_events(project_id, created_at DESC);

CREATE TABLE system_state (
    key        text PRIMARY KEY,
    value      jsonb NOT NULL DEFAULT '{}'::jsonb,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS system_state;
DROP TABLE IF EXISTS alert_events;
DROP TABLE IF EXISTS alert_states;
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_environment_fk;
ALTER TABLE alert_rules DROP COLUMN IF EXISTS updated_at;
ALTER TABLE alert_rules DROP COLUMN IF EXISTS environment_id;
ALTER TABLE alert_rules DROP COLUMN IF EXISTS name;
DROP TABLE IF EXISTS cohorts;
