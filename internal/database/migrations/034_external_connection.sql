CREATE TABLE ya_external_connection (
    id bigserial PRIMARY KEY,
    name varchar(128) NOT NULL,
    base_url varchar(512) NOT NULL,
    allowed_hosts jsonb NOT NULL DEFAULT '[]'::jsonb,
    credential_ref varchar(128) NOT NULL DEFAULT '',
    auth_header varchar(64) NOT NULL DEFAULT 'Authorization',
    enabled boolean NOT NULL DEFAULT false,
    remark varchar(255) NOT NULL DEFAULT '',
    create_uid bigint NOT NULL DEFAULT 0,
    update_uid bigint NOT NULL DEFAULT 0,
    create_time timestamptz NOT NULL DEFAULT now(),
    update_time timestamptz NOT NULL DEFAULT now(),
    UNIQUE (name)
);

CREATE TABLE ya_external_operation (
    id bigserial PRIMARY KEY,
    connection_id bigint NOT NULL REFERENCES ya_external_connection(id) ON DELETE CASCADE,
    name varchar(128) NOT NULL,
    method varchar(8) NOT NULL DEFAULT 'POST',
    path varchar(512) NOT NULL,
    timeout_ms integer NOT NULL DEFAULT 5000 CHECK (timeout_ms > 0 AND timeout_ms <= 60000),
    idempotent boolean NOT NULL DEFAULT false,
    sample_response jsonb NOT NULL DEFAULT '{}'::jsonb,
    enabled boolean NOT NULL DEFAULT true,
    create_uid bigint NOT NULL DEFAULT 0,
    update_uid bigint NOT NULL DEFAULT 0,
    create_time timestamptz NOT NULL DEFAULT now(),
    update_time timestamptz NOT NULL DEFAULT now(),
    UNIQUE (connection_id, name)
);
