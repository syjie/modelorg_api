UPDATE ya_entity_automation_run_action
SET target_locked = true
WHERE action_type = 'update_record'
  AND left(COALESCE(config_json->>'record_ref', ''), 6) = 'field:'
  AND target_locked = false;
