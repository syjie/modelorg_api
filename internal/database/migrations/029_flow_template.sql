CREATE TABLE ya_flow_template (
    id bigserial PRIMARY KEY,
    name varchar(128) NOT NULL,
    kind varchar(16) NOT NULL CHECK (kind IN ('fields','layout','nodes','branch')),
    role_ids_json jsonb NOT NULL DEFAULT '[]',
    revision integer NOT NULL CHECK (revision > 0),
    disabled boolean NOT NULL DEFAULT false,
    create_uid bigint NOT NULL,
    update_time timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE ya_flow_template_version (
    id bigserial PRIMARY KEY,
    template_id bigint NOT NULL REFERENCES ya_flow_template(id),
    revision integer NOT NULL,
    definition_json jsonb NOT NULL,
    create_uid bigint NOT NULL,
    create_time timestamptz NOT NULL DEFAULT now(),
    UNIQUE (template_id, revision)
);
