CREATE TABLE IF NOT EXISTS ya_entity_rule (
    id bigserial PRIMARY KEY,
    entity_id bigint NOT NULL,
    rule_key varchar(64) NOT NULL,
    name varchar(128) NOT NULL DEFAULT '',
    enabled boolean NOT NULL DEFAULT true,
    priority integer NOT NULL DEFAULT 0,
    trigger_code varchar(32) NOT NULL DEFAULT 'submit',
    definition_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    create_uid bigint NOT NULL DEFAULT 0,
    update_uid bigint NOT NULL DEFAULT 0,
    create_time timestamptz NOT NULL DEFAULT now(),
    update_time timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT uq_entity_rule_key UNIQUE (entity_id, rule_key)
);

CREATE INDEX IF NOT EXISTS idx_entity_rule_entity_priority
    ON ya_entity_rule (entity_id, enabled, priority);
