-- 正式签署快照独立留存，不随个人签名更换或删除而修改。
CREATE TABLE ya_record_signature (
    id bigserial PRIMARY KEY,
    entity_id bigint NOT NULL REFERENCES ya_entity(id),
    field_id bigint NOT NULL REFERENCES ya_entity_field(id),
    record_id bigint NOT NULL CHECK (record_id > 0),
    signer_uid bigint NOT NULL REFERENCES ya_user(id),
    request_id varchar(64) NOT NULL,
    source varchar(16) NOT NULL CHECK (source IN ('drawn', 'stored')),
    signed_at timestamptz NOT NULL DEFAULT now(),
    image bytea NOT NULL,
    UNIQUE (signer_uid, request_id)
);
CREATE INDEX ya_record_signature_context ON ya_record_signature(entity_id, record_id, field_id);
