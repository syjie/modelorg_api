CREATE TABLE IF NOT EXISTS ya_entity_master_detail_operation (
    id BIGSERIAL PRIMARY KEY,
    entity_id BIGINT NOT NULL,
    request_uid BIGINT NOT NULL,
    request_id VARCHAR(128) NOT NULL,
    operation_type VARCHAR(16) NOT NULL,
    payload_hash VARCHAR(64) NOT NULL,
    parent_record_id BIGINT NOT NULL DEFAULT 0,
    result_update_time TIMESTAMPTZ,
    create_time TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_entity_master_detail_operation_type
        CHECK (operation_type IN ('create', 'update'))
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_entity_master_detail_request
    ON ya_entity_master_detail_operation (entity_id, request_uid, request_id);
CREATE INDEX IF NOT EXISTS idx_entity_master_detail_operation_parent
    ON ya_entity_master_detail_operation (entity_id, parent_record_id);

CREATE TABLE IF NOT EXISTS ya_entity_master_detail_operation_row (
    id BIGSERIAL PRIMARY KEY,
    operation_id BIGINT NOT NULL,
    relation_id BIGINT NOT NULL,
    client_row_id VARCHAR(128) NOT NULL,
    record_id BIGINT NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_entity_master_detail_operation_row
    ON ya_entity_master_detail_operation_row (operation_id, relation_id, client_row_id);
CREATE INDEX IF NOT EXISTS idx_entity_master_detail_operation_row_record
    ON ya_entity_master_detail_operation_row (record_id);
