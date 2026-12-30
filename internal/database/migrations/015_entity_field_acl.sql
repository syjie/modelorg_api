ALTER TABLE ya_entity
    ADD COLUMN IF NOT EXISTS field_acl_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS design_revision BIGINT NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS ya_entity_field_acl (
    id BIGSERIAL PRIMARY KEY,
    entity_id BIGINT NOT NULL,
    role_id BIGINT NOT NULL,
    field_id BIGINT NOT NULL,
    access VARCHAR(16) NOT NULL DEFAULT 'hidden',
    create_time TIMESTAMPTZ NOT NULL DEFAULT now(),
    update_time TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_entity_field_acl_access CHECK (access IN ('hidden', 'read', 'edit'))
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_entity_field_acl_role_field
    ON ya_entity_field_acl (entity_id, role_id, field_id);
CREATE INDEX IF NOT EXISTS idx_entity_field_acl_role
    ON ya_entity_field_acl (entity_id, role_id);
