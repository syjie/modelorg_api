ALTER TABLE ya_entity_field
    ADD COLUMN IF NOT EXISTS formula_json JSONB;

CREATE TABLE IF NOT EXISTS ya_entity_unique_rule (
    id BIGSERIAL PRIMARY KEY,
    entity_id BIGINT NOT NULL,
    rule_key VARCHAR(64) NOT NULL,
    name VARCHAR(128) NOT NULL,
    fields_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    ignore_empty BOOLEAN NOT NULL DEFAULT TRUE,
    ignore_case BOOLEAN NOT NULL DEFAULT FALSE,
    include_deleted BOOLEAN NOT NULL DEFAULT FALSE,
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    index_name VARCHAR(63) NOT NULL DEFAULT '',
    create_uid BIGINT NOT NULL DEFAULT 0,
    update_uid BIGINT NOT NULL DEFAULT 0,
    create_time TIMESTAMPTZ NOT NULL DEFAULT now(),
    update_time TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_entity_unique_rule_key
    ON ya_entity_unique_rule (entity_id, rule_key);
CREATE INDEX IF NOT EXISTS idx_entity_unique_rule_entity
    ON ya_entity_unique_rule (entity_id);

CREATE TABLE IF NOT EXISTS ya_entity_maintenance_task (
    id BIGSERIAL PRIMARY KEY,
    entity_id BIGINT NOT NULL,
    field_id BIGINT NOT NULL,
    task_type VARCHAR(32) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'pending',
    config_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    cursor_id BIGINT NOT NULL DEFAULT 0,
    total BIGINT NOT NULL DEFAULT 0,
    processed BIGINT NOT NULL DEFAULT 0,
    failed BIGINT NOT NULL DEFAULT 0,
    message VARCHAR(500) NOT NULL DEFAULT '',
    create_uid BIGINT NOT NULL DEFAULT 0,
    update_uid BIGINT NOT NULL DEFAULT 0,
    create_time TIMESTAMPTZ NOT NULL DEFAULT now(),
    update_time TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_entity_maintenance_task_entity
    ON ya_entity_maintenance_task (entity_id, id DESC);
