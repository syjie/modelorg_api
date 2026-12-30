CREATE TABLE IF NOT EXISTS ya_entity_view (
    id BIGSERIAL PRIMARY KEY,
    entity_id BIGINT NOT NULL,
    name VARCHAR(128) NOT NULL,
    scope VARCHAR(16) NOT NULL,
    owner_uid BIGINT NOT NULL DEFAULT 0,
    view_type VARCHAR(16) NOT NULL DEFAULT 'list',
    config_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    is_default BOOLEAN NOT NULL DEFAULT false,
    create_uid BIGINT NOT NULL DEFAULT 0,
    update_uid BIGINT NOT NULL DEFAULT 0,
    create_time TIMESTAMPTZ NOT NULL DEFAULT now(),
    update_time TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_entity_view_scope
        CHECK (scope IN ('personal', 'shared')),
    CONSTRAINT chk_entity_view_type
        CHECK (view_type IN ('list', 'kanban', 'calendar'))
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_entity_view_name
    ON ya_entity_view (entity_id, scope, owner_uid, name);
CREATE UNIQUE INDEX IF NOT EXISTS uk_entity_view_personal_default
    ON ya_entity_view (entity_id, owner_uid)
    WHERE scope = 'personal' AND is_default = true;
CREATE UNIQUE INDEX IF NOT EXISTS uk_entity_view_shared_default
    ON ya_entity_view (entity_id)
    WHERE scope = 'shared' AND is_default = true;
CREATE INDEX IF NOT EXISTS idx_entity_view_entity
    ON ya_entity_view (entity_id, view_type, update_time DESC);

CREATE TABLE IF NOT EXISTS ya_entity_view_grant (
    id BIGSERIAL PRIMARY KEY,
    view_id BIGINT NOT NULL,
    role_id BIGINT NOT NULL,
    create_time TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_entity_view_grant
    ON ya_entity_view_grant (view_id, role_id);
CREATE INDEX IF NOT EXISTS idx_entity_view_grant_role
    ON ya_entity_view_grant (role_id, view_id);
