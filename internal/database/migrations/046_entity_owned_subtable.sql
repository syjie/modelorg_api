-- 专属子表隶属于一个主实体和一个稳定字段编码。
ALTER TABLE ya_entity
    ADD COLUMN owner_entity_id bigint REFERENCES ya_entity(id),
    ADD COLUMN owner_field_code varchar(64) NOT NULL DEFAULT '';
CREATE UNIQUE INDEX ya_entity_owned_subtable_key
    ON ya_entity(owner_entity_id, owner_field_code)
    WHERE owner_entity_id IS NOT NULL;
