ALTER TABLE ya_entity_automation_run_action
    ADD COLUMN IF NOT EXISTS reconciled_uid bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS reconciled_time timestamptz,
    ADD COLUMN IF NOT EXISTS reconciliation_note varchar(500) NOT NULL DEFAULT '';
