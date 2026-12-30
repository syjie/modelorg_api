CREATE TABLE ya_entity_automation_action (
    id bigserial PRIMARY KEY,
    automation_id bigint NOT NULL REFERENCES ya_entity_automation(id) ON DELETE CASCADE,
    entity_id bigint NOT NULL REFERENCES ya_entity(id),
    seq integer NOT NULL CHECK (seq > 0),
    action_type varchar(32) NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    config_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    create_uid bigint NOT NULL DEFAULT 0,
    update_uid bigint NOT NULL DEFAULT 0,
    create_time timestamptz NOT NULL DEFAULT now(),
    update_time timestamptz NOT NULL DEFAULT now(),
    UNIQUE (automation_id, seq)
);

CREATE TABLE ya_entity_automation_run_action (
    id bigserial PRIMARY KEY,
    run_id bigint NOT NULL REFERENCES ya_entity_automation_run(id) ON DELETE CASCADE,
    automation_id bigint NOT NULL,
    seq integer NOT NULL,
    action_type varchar(32) NOT NULL,
    idempotency_key varchar(255) NOT NULL UNIQUE,
    status varchar(16) NOT NULL DEFAULT 'pending',
    target_entity_id bigint NOT NULL DEFAULT 0,
    target_record_id bigint NOT NULL DEFAULT 0,
    result_summary varchar(500) NOT NULL DEFAULT '',
    error_summary text NOT NULL DEFAULT '',
    attempts integer NOT NULL DEFAULT 0,
    lease_until timestamptz,
    create_time timestamptz NOT NULL DEFAULT now(),
    update_time timestamptz NOT NULL DEFAULT now(),
    finish_time timestamptz,
    UNIQUE (run_id, seq)
);

ALTER TABLE ya_entity_automation_run
    ADD COLUMN IF NOT EXISTS actor_uid bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS changed_fields jsonb NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS trigger_chain varchar(1024) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS scheduled_for timestamptz;
