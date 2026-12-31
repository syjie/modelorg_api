-- 每人一份可撤销的手写签名存档，保留修订号用于本次签署确认。
CREATE TABLE ya_user_signature (
    user_id bigint PRIMARY KEY REFERENCES ya_user(id),
    revision bigint NOT NULL CHECK (revision > 0),
    active boolean NOT NULL DEFAULT true,
    image bytea,
    update_time timestamptz NOT NULL DEFAULT now()
);
