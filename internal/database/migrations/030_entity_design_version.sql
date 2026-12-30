CREATE TABLE ya_entity_design_version (
    id bigserial PRIMARY KEY,
    entity_id bigint NOT NULL REFERENCES ya_entity(id),
    version_no integer NOT NULL,
    design_json jsonb NOT NULL,
    source varchar(32) NOT NULL,
    create_uid bigint NOT NULL,
    create_time timestamptz NOT NULL DEFAULT now(),
    UNIQUE(entity_id, version_no),
    UNIQUE(entity_id, id)
);

ALTER TABLE ya_entity ADD COLUMN published_version_id bigint,
    ADD CONSTRAINT fk_entity_published_version FOREIGN KEY (id, published_version_id)
    REFERENCES ya_entity_design_version(entity_id, id);
