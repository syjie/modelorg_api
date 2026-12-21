-- 阶段 3：附件与站内消息

CREATE TABLE IF NOT EXISTS ya_attachment (
    id            bigserial PRIMARY KEY,
    name          varchar(255) NOT NULL,
    original_name varchar(255) NOT NULL DEFAULT '',
    mime          varchar(128) NOT NULL DEFAULT '',
    ext           varchar(32) NOT NULL DEFAULT '',
    size          bigint NOT NULL DEFAULT 0,
    storage_path  varchar(512) NOT NULL DEFAULT '',
    entity_id     bigint NOT NULL DEFAULT 0,
    record_id     bigint NOT NULL DEFAULT 0,
    upload_uid    bigint NOT NULL DEFAULT 0,
    is_deleted    boolean NOT NULL DEFAULT false,
    create_time   timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_attachment_upload_uid ON ya_attachment (upload_uid);
CREATE INDEX IF NOT EXISTS idx_attachment_entity_record ON ya_attachment (entity_id, record_id);
CREATE INDEX IF NOT EXISTS idx_attachment_create_time ON ya_attachment (create_time);

CREATE TABLE IF NOT EXISTS ya_message (
    id           bigserial PRIMARY KEY,
    title        varchar(255) NOT NULL DEFAULT '',
    content      text NOT NULL DEFAULT '',
    type         varchar(16) NOT NULL DEFAULT 'system',
    sender_uid   bigint NOT NULL DEFAULT 0,
    receiver_uid bigint NOT NULL DEFAULT 0,
    biz_type     varchar(64) NOT NULL DEFAULT '',
    biz_id       bigint NOT NULL DEFAULT 0,
    is_read      boolean NOT NULL DEFAULT false,
    read_time    timestamptz,
    is_deleted   boolean NOT NULL DEFAULT false,
    create_time  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_message_receiver ON ya_message (receiver_uid, is_deleted, is_read);
CREATE INDEX IF NOT EXISTS idx_message_receiver_time ON ya_message (receiver_uid, create_time DESC);
CREATE INDEX IF NOT EXISTS idx_message_receiver_list ON ya_message (receiver_uid, is_deleted, create_time DESC);
CREATE INDEX IF NOT EXISTS idx_message_sender ON ya_message (sender_uid);
CREATE INDEX IF NOT EXISTS idx_message_biz ON ya_message (biz_type, biz_id);
