CREATE INDEX IF NOT EXISTS idx_flow_instance_parent_branch
    ON ya_flow_instance (parent_branch_id);

CREATE INDEX IF NOT EXISTS idx_flow_instance_nesting_depth
    ON ya_flow_instance (nesting_depth);
