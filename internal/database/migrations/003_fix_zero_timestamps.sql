-- 修复存量零值时间：GORM 零值 0001-01-01 的存量行回填为当前时间
-- （应用层已用 autoCreateTime/autoUpdateTime 修复新写入，本迁移只修历史数据）。
UPDATE ya_dept            SET create_time = now() WHERE create_time = '0001-01-01 00:00:00+00';
UPDATE ya_dept            SET update_time = now() WHERE update_time = '0001-01-01 00:00:00+00';
UPDATE ya_role            SET create_time = now() WHERE create_time = '0001-01-01 00:00:00+00';
UPDATE ya_role            SET update_time = now() WHERE update_time = '0001-01-01 00:00:00+00';
UPDATE ya_menu            SET create_time = now() WHERE create_time = '0001-01-01 00:00:00+00';
UPDATE ya_menu            SET update_time = now() WHERE update_time = '0001-01-01 00:00:00+00';
UPDATE ya_user            SET create_time = now() WHERE create_time = '0001-01-01 00:00:00+00';
UPDATE ya_user            SET update_time = now() WHERE update_time = '0001-01-01 00:00:00+00';
UPDATE ya_system_log      SET create_time = now() WHERE create_time = '0001-01-01 00:00:00+00';
UPDATE ya_entity          SET create_time = now() WHERE create_time = '0001-01-01 00:00:00+00';
UPDATE ya_entity          SET update_time = now() WHERE update_time = '0001-01-01 00:00:00+00';
UPDATE ya_entity_field    SET create_time = now() WHERE create_time = '0001-01-01 00:00:00+00';
UPDATE ya_entity_field    SET update_time = now() WHERE update_time = '0001-01-01 00:00:00+00';
UPDATE ya_entity_relation SET create_time = now() WHERE create_time = '0001-01-01 00:00:00+00';
UPDATE ya_entity_relation SET update_time = now() WHERE update_time = '0001-01-01 00:00:00+00';
UPDATE ya_entity_layout   SET create_time = now() WHERE create_time = '0001-01-01 00:00:00+00';
UPDATE ya_entity_layout   SET update_time = now() WHERE update_time = '0001-01-01 00:00:00+00';
UPDATE ya_entity_acl      SET create_time = now() WHERE create_time = '0001-01-01 00:00:00+00';
UPDATE ya_entity_acl      SET update_time = now() WHERE update_time = '0001-01-01 00:00:00+00';
UPDATE ya_entity_serial   SET create_time = now() WHERE create_time = '0001-01-01 00:00:00+00';
