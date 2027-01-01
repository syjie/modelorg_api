-- 首版草稿没有线上版本，基线在首次发布事务中建立。
ALTER TABLE ya_entity_design_draft ALTER COLUMN base_version_id DROP NOT NULL;
