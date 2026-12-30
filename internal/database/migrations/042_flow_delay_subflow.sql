ALTER TABLE ya_flow_instance
    ADD COLUMN IF NOT EXISTS flow_version_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS parent_instance_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS parent_branch_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS parent_execution_id bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS nesting_depth integer NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS idx_flow_instance_parent
    ON ya_flow_instance (parent_instance_id);

CREATE INDEX IF NOT EXISTS idx_flow_instance_parent_execution
    ON ya_flow_instance (parent_execution_id);

CREATE INDEX IF NOT EXISTS idx_flow_instance_flow_version
    ON ya_flow_instance (flow_version_id);
