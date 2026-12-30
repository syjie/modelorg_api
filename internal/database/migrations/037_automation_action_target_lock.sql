ALTER TABLE ya_entity_automation_run_action
    ADD COLUMN IF NOT EXISTS target_locked boolean NOT NULL DEFAULT false;
