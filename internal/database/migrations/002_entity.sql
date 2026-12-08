-- 阶段 1：实体元数据 5 表 + 流水号计数
-- JSON 仅用于元数据（字段定义/关系配置/翻译），实体业务数据一律真实列。

CREATE TABLE IF NOT EXISTS ya_entity (
    id           bigserial PRIMARY KEY,
    name         varchar(64) NOT NULL,
    api_name     varchar(64) NOT NULL UNIQUE,
    title_field  varchar(64) NOT NULL DEFAULT 'title',
    acl_mode     varchar(16) NOT NULL DEFAULT 'all', -- private | dept | all
    acl_uid_json jsonb,
    status       int NOT NULL DEFAULT 0,            -- 0 草稿 / 1 已发布 / 2 已下架
    version      int NOT NULL DEFAULT 0,
    labels_json  jsonb,
    is_system    boolean NOT NULL DEFAULT false,
    remark       varchar(255) NOT NULL DEFAULT '',
    create_uid   bigint NOT NULL DEFAULT 0,
    update_uid   bigint NOT NULL DEFAULT 0,
    create_time  timestamptz NOT NULL DEFAULT now(),
    update_time  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_entity_status ON ya_entity (status);

CREATE TABLE IF NOT EXISTS ya_entity_field (
    id             bigserial PRIMARY KEY,
    entity_id      bigint NOT NULL,
    field          varchar(64) NOT NULL,
    type           varchar(32) NOT NULL,
    label          varchar(128) NOT NULL,
    validate_json  jsonb,
    options_json   jsonb,
    props_json     jsonb,
    default_source varchar(32) NOT NULL DEFAULT '',
    sort           int NOT NULL DEFAULT 0,
    status         int NOT NULL DEFAULT 1,           -- 1 启用 / 0 停用
    labels_json    jsonb,
    is_system      boolean NOT NULL DEFAULT false,
    create_uid     bigint NOT NULL DEFAULT 0,
    update_uid     bigint NOT NULL DEFAULT 0,
    create_time    timestamptz NOT NULL DEFAULT now(),
    update_time    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (entity_id, field)
);

CREATE INDEX IF NOT EXISTS idx_entity_field_entity ON ya_entity_field (entity_id);

CREATE TABLE IF NOT EXISTS ya_entity_relation (
    id                    bigserial PRIMARY KEY,
    entity_id             bigint NOT NULL,
    type                  varchar(16) NOT NULL,       -- lookup | master_detail
    field_id              bigint NOT NULL DEFAULT 0,
    target_entity_id      bigint NOT NULL,
    relation_name         varchar(64) NOT NULL DEFAULT '',
    inverse_relation_name varchar(64) NOT NULL DEFAULT '',
    cascade_delete        boolean NOT NULL DEFAULT false,
    field_filters_json    jsonb,
    display_fields_json   jsonb,
    title_field           varchar(64) NOT NULL DEFAULT 'title',
    writeback_json        jsonb,
    create_time           timestamptz NOT NULL DEFAULT now(),
    update_time           timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_entity_relation_entity ON ya_entity_relation (entity_id);

CREATE TABLE IF NOT EXISTS ya_entity_layout (
    id                     bigserial PRIMARY KEY,
    entity_id              bigint NOT NULL,
    layout_type            varchar(16) NOT NULL,       -- new | detail | list | mobile
    name                   varchar(64) NOT NULL DEFAULT '',
    schema_json            jsonb,
    schema_version         int NOT NULL DEFAULT 1,
    business_type_ids_json jsonb,
    role_ids_json          jsonb,
    is_default             boolean NOT NULL DEFAULT false,
    create_uid             bigint NOT NULL DEFAULT 0,
    update_uid             bigint NOT NULL DEFAULT 0,
    create_time            timestamptz NOT NULL DEFAULT now(),
    update_time            timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_entity_layout_entity ON ya_entity_layout (entity_id, layout_type);

CREATE TABLE IF NOT EXISTS ya_entity_acl (
    id          bigserial PRIMARY KEY,
    entity_id   bigint NOT NULL,
    role_id     bigint NOT NULL,
    can_view    boolean NOT NULL DEFAULT false,
    can_create  boolean NOT NULL DEFAULT false,
    can_edit    boolean NOT NULL DEFAULT false,
    can_delete  boolean NOT NULL DEFAULT false,
    create_time timestamptz NOT NULL DEFAULT now(),
    update_time timestamptz NOT NULL DEFAULT now(),
    UNIQUE (entity_id, role_id)
);

CREATE INDEX IF NOT EXISTS idx_entity_acl_entity ON ya_entity_acl (entity_id);

CREATE TABLE IF NOT EXISTS ya_entity_serial (
    id          bigserial PRIMARY KEY,
    entity_id   bigint NOT NULL,
    field       varchar(64) NOT NULL,
    year        int NOT NULL DEFAULT 0,
    month       int NOT NULL DEFAULT 0,
    day         int NOT NULL DEFAULT 0,
    seq         bigint NOT NULL DEFAULT 0,
    create_time timestamptz NOT NULL DEFAULT now(),
    UNIQUE (entity_id, field, year, month, day)
);
