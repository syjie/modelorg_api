CREATE UNIQUE INDEX IF NOT EXISTS uk_flow_fork_batch_source
    ON ya_flow_fork_batch (instance_id, source_branch_id, fork_node_key);
