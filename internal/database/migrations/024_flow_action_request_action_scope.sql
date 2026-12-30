DROP INDEX IF EXISTS uk_flow_action_request;

CREATE UNIQUE INDEX IF NOT EXISTS uk_flow_action_request
    ON ya_flow_action_request
    (instance_id, actor_uid, action_type, request_id);
