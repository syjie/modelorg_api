CREATE TABLE ya_entity_design_draft (
    entity_id bigint PRIMARY KEY REFERENCES ya_entity(id),
    base_version_id bigint NOT NULL,
    revision bigint NOT NULL CHECK (revision > 0),
    design_json jsonb NOT NULL,
    source varchar(32) NOT NULL,
    update_uid bigint NOT NULL,
    update_time timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (entity_id, base_version_id) REFERENCES ya_entity_design_version(entity_id, id)
);
