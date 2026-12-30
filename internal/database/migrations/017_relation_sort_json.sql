ALTER TABLE ya_entity_relation
    ADD COLUMN IF NOT EXISTS sort_json jsonb NOT NULL DEFAULT '{}'::jsonb;
