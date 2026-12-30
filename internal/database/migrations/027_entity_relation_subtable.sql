ALTER TABLE ya_entity_relation
    ADD COLUMN IF NOT EXISTS subtable_json jsonb NOT NULL DEFAULT '{}'::jsonb;
