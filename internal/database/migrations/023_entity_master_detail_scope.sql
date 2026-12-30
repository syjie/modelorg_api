ALTER TABLE ya_entity_master_detail_operation
    ADD COLUMN IF NOT EXISTS scope_type VARCHAR(32) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS scope_id BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS scope_ref BIGINT NOT NULL DEFAULT 0;

DROP INDEX IF EXISTS uk_entity_master_detail_request;

CREATE UNIQUE INDEX IF NOT EXISTS uk_entity_master_detail_request_scoped
    ON ya_entity_master_detail_operation
    (entity_id, request_uid, scope_type, scope_id, scope_ref, request_id);
