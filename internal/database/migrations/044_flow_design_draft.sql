ALTER TABLE ya_flow_definition ADD COLUMN published_version_id bigint
    REFERENCES ya_flow_design_version(id);

CREATE TABLE ya_flow_design_draft (
    flow_id bigint PRIMARY KEY REFERENCES ya_flow_definition(id),
    base_version_id bigint NOT NULL REFERENCES ya_flow_design_version(id),
    source_version_id bigint NOT NULL REFERENCES ya_flow_design_version(id),
    revision bigint NOT NULL CHECK (revision > 0),
    design_json jsonb NOT NULL,
    update_uid bigint NOT NULL,
    update_time timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE ya_flow_design_release (
    id bigserial PRIMARY KEY,
    flow_id bigint NOT NULL REFERENCES ya_flow_definition(id),
    request_id varchar(128) NOT NULL,
    base_version_id bigint NOT NULL REFERENCES ya_flow_design_version(id),
    revision bigint NOT NULL,
    fingerprint varchar(64) NOT NULL,
    version_id bigint NOT NULL REFERENCES ya_flow_design_version(id),
    version integer NOT NULL,
    create_uid bigint NOT NULL,
    create_time timestamptz NOT NULL DEFAULT now(),
    UNIQUE (flow_id, request_id)
);

UPDATE ya_flow_definition AS def
SET published_version_id = (
    SELECT history.id FROM ya_flow_design_version AS history
    WHERE history.flow_id = def.id AND history.source = 'publish'
      AND history.name = def.name AND history.icon = def.icon
      AND history.description = def.description AND history.group_id = def.group_id
      AND history.type = def.type AND history.bg_color = def.bg_color
      AND history.settings_json = coalesce(def.settings_json, '{}')
      AND history.form_json = def.form_json AND history.fill_json = def.fill_json
      AND history.flow_json = def.flow_json AND def.flow_json <> '[]'::jsonb
    ORDER BY history.version_no DESC LIMIT 1
) WHERE def.status = 1;
