ALTER TABLE ya_flow_task
    ADD COLUMN IF NOT EXISTS branch_id bigint NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS idx_flow_task_instance_branch
    ON ya_flow_task (instance_id, branch_id);

ALTER TABLE ya_flow_instance
    ADD COLUMN IF NOT EXISTS paused_at timestamptz;

CREATE TABLE IF NOT EXISTS ya_flow_branch (
    id bigserial PRIMARY KEY,
    instance_id bigint NOT NULL,
    fork_batch_id bigint NOT NULL DEFAULT 0,
    parent_branch_id bigint NOT NULL DEFAULT 0,
    fork_node_key varchar(64) NOT NULL DEFAULT '',
    node_key varchar(64) NOT NULL DEFAULT '',
    branch_no int NOT NULL DEFAULT 0,
    status varchar(16) NOT NULL DEFAULT 'active',
    version int NOT NULL DEFAULT 1,
    arrived_at timestamptz,
    completed_at timestamptz,
    create_time timestamptz NOT NULL DEFAULT now(),
    update_time timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_flow_branch_instance_status
    ON ya_flow_branch (instance_id, status);

CREATE TABLE IF NOT EXISTS ya_flow_fork_batch (
    id bigserial PRIMARY KEY,
    instance_id bigint NOT NULL,
    fork_node_key varchar(64) NOT NULL,
    join_node_key varchar(64) NOT NULL DEFAULT '',
    join_mode varchar(16) NOT NULL DEFAULT 'all',
    required_count int NOT NULL DEFAULT 0,
    source_branch_id bigint NOT NULL DEFAULT 0,
    status varchar(16) NOT NULL DEFAULT 'running',
    create_time timestamptz NOT NULL DEFAULT now(),
    update_time timestamptz NOT NULL DEFAULT now(),
    finish_time timestamptz
);

CREATE INDEX IF NOT EXISTS idx_flow_fork_batch_instance_status
    ON ya_flow_fork_batch (instance_id, status);

CREATE TABLE IF NOT EXISTS ya_flow_join_arrival (
    id bigserial PRIMARY KEY,
    instance_id bigint NOT NULL,
    fork_batch_id bigint NOT NULL,
    join_node_key varchar(64) NOT NULL,
    branch_id bigint NOT NULL,
    create_time timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_flow_join_arrival_branch
    ON ya_flow_join_arrival (branch_id);

CREATE TABLE IF NOT EXISTS ya_flow_node_execution (
    id bigserial PRIMARY KEY,
    instance_id bigint NOT NULL,
    branch_id bigint NOT NULL DEFAULT 0,
    node_key varchar(64) NOT NULL,
    node_type varchar(32) NOT NULL,
    round_no int NOT NULL DEFAULT 1,
    status varchar(16) NOT NULL DEFAULT 'pending',
    attempts int NOT NULL DEFAULT 0,
    due_at timestamptz,
    remaining_seconds bigint NOT NULL DEFAULT 0,
    timing_mode varchar(16) NOT NULL DEFAULT '',
    pause_started_at timestamptz,
    lease_until timestamptz,
    target_entity_id bigint NOT NULL DEFAULT 0,
    target_record_id bigint NOT NULL DEFAULT 0,
    child_instance_id bigint NOT NULL DEFAULT 0,
    idempotency_key varchar(255) NOT NULL,
    result_summary varchar(500) NOT NULL DEFAULT '',
    error_summary text NOT NULL DEFAULT '',
    reconciled_uid bigint NOT NULL DEFAULT 0,
    reconciled_time timestamptz,
    reconciliation_note varchar(500) NOT NULL DEFAULT '',
    create_time timestamptz NOT NULL DEFAULT now(),
    update_time timestamptz NOT NULL DEFAULT now(),
    finish_time timestamptz
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_flow_node_execution_idempotency
    ON ya_flow_node_execution (idempotency_key);

CREATE INDEX IF NOT EXISTS idx_flow_node_execution_due
    ON ya_flow_node_execution (status, due_at);

CREATE INDEX IF NOT EXISTS idx_flow_node_execution_child
    ON ya_flow_node_execution (child_instance_id, status);
