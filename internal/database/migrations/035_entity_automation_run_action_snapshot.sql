ALTER TABLE ya_entity_automation_run_action
    ADD COLUMN IF NOT EXISTS config_json jsonb NOT NULL DEFAULT '{}'::jsonb;

UPDATE ya_entity_automation_run_action AS run_action
SET config_json = action.config_json
FROM ya_entity_automation_action AS action
WHERE run_action.config_json = '{}'::jsonb
  AND action.automation_id = run_action.automation_id
  AND action.seq = run_action.seq;
