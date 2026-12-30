CREATE UNIQUE INDEX IF NOT EXISTS uk_flow_branch_batch_slot
    ON ya_flow_branch (fork_batch_id, branch_no)
    WHERE fork_batch_id > 0 AND branch_no > 0;
