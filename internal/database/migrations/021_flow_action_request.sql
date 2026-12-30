CREATE TABLE IF NOT EXISTS ya_flow_action_request (
    id BIGSERIAL PRIMARY KEY,
    instance_id BIGINT NOT NULL,
    actor_uid BIGINT NOT NULL,
    request_id VARCHAR(128) NOT NULL,
    action_type VARCHAR(16) NOT NULL,
    task_id BIGINT NOT NULL DEFAULT 0,
    payload_hash VARCHAR(64) NOT NULL,
    create_time TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_flow_action_request_type
        CHECK (action_type IN ('approve', 'resubmit'))
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_flow_action_request
    ON ya_flow_action_request (instance_id, actor_uid, request_id);
CREATE INDEX IF NOT EXISTS idx_flow_action_request_task
    ON ya_flow_action_request (task_id);
