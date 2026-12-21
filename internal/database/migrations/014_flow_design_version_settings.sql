-- 014：流程设计历史快照补齐 settings_json

ALTER TABLE ya_flow_design_version
    ADD COLUMN IF NOT EXISTS settings_json jsonb NOT NULL DEFAULT '{}'::jsonb;
