CREATE TABLE IF NOT EXISTS ya_entity_template (
    id BIGSERIAL PRIMARY KEY,
    name VARCHAR(128) NOT NULL,
    description VARCHAR(500) NOT NULL DEFAULT '',
    source_entity_id BIGINT NOT NULL,
    revision INTEGER NOT NULL DEFAULT 1,
    definition_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    create_uid BIGINT NOT NULL DEFAULT 0,
    update_uid BIGINT NOT NULL DEFAULT 0,
    create_time TIMESTAMPTZ NOT NULL DEFAULT now(),
    update_time TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_entity_template_revision CHECK (revision > 0)
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_entity_template_name
    ON ya_entity_template (name);
CREATE INDEX IF NOT EXISTS idx_entity_template_source
    ON ya_entity_template (source_entity_id, update_time DESC);
