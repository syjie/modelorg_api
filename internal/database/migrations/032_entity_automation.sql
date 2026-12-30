CREATE TABLE ya_entity_automation (
    id bigserial PRIMARY KEY,
    entity_id bigint NOT NULL REFERENCES ya_entity(id),
    name varchar(128) NOT NULL,
    trigger_type varchar(32) NOT NULL,
    trigger_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    condition_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    enabled boolean NOT NULL DEFAULT false,
    version integer NOT NULL DEFAULT 1 CHECK (version > 0),
    run_as_uid bigint NOT NULL REFERENCES ya_user(id),
    failure_policy varchar(16) NOT NULL DEFAULT 'pause',
    create_uid bigint NOT NULL DEFAULT 0,
    update_uid bigint NOT NULL DEFAULT 0,
    create_time timestamptz NOT NULL DEFAULT now(),
    update_time timestamptz NOT NULL DEFAULT now(),
    UNIQUE(entity_id, name)
);
CREATE TABLE ya_entity_automation_run (
    id bigserial PRIMARY KEY,
    automation_id bigint NOT NULL REFERENCES ya_entity_automation(id),
    automation_version integer NOT NULL,
    entity_id bigint NOT NULL REFERENCES ya_entity(id),
    record_id bigint NOT NULL,
    change_key varchar(128) NOT NULL,
    idempotency_key varchar(255) NOT NULL UNIQUE,
    status varchar(16) NOT NULL,
    condition_matched boolean NOT NULL DEFAULT false,
    trigger_depth integer NOT NULL DEFAULT 0,
    parent_run_id bigint NOT NULL DEFAULT 0,
    error_summary text NOT NULL DEFAULT '',
    attempts integer NOT NULL DEFAULT 0,
    next_run_time timestamptz,
    lease_until timestamptz,
    create_time timestamptz NOT NULL DEFAULT now(),
    finish_time timestamptz
);
CREATE INDEX idx_entity_automation_run_recent ON ya_entity_automation_run (automation_id, create_time DESC);
