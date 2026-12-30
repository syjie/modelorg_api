CREATE TABLE IF NOT EXISTS ya_flow_instance_request (
    id BIGSERIAL PRIMARY KEY,
    flow_id BIGINT NOT NULL,
    applicant_uid BIGINT NOT NULL,
    request_id VARCHAR(128) NOT NULL,
    payload_hash VARCHAR(64) NOT NULL,
    instance_id BIGINT NOT NULL DEFAULT 0,
    create_time TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_flow_instance_request
    ON ya_flow_instance_request (flow_id, applicant_uid, request_id);
CREATE INDEX IF NOT EXISTS idx_flow_instance_request_instance
    ON ya_flow_instance_request (instance_id);
