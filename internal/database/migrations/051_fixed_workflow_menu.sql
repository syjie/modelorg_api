-- 明确区分业务实体分组和固定功能入口。
ALTER TABLE ya_menu ADD COLUMN IF NOT EXISTS is_entity_group boolean NOT NULL DEFAULT false;
UPDATE ya_menu SET is_entity_group = true
WHERE parent_id = 0 AND target_type = 'group' AND title NOT IN ('流程', '系统管理');

-- 将历史流程入口迁移为内置页面，保留菜单 ID、显示状态和角色授权。
UPDATE ya_menu SET target_type = 'page', target_key = 'flows', target_id = 0,
    path = '/app/flows', is_entity_group = false, update_time = now()
WHERE id = (
    SELECT id FROM ya_menu WHERE parent_id = 0 AND target_type = 'group' AND title = '流程' ORDER BY id LIMIT 1
) AND NOT EXISTS (SELECT 1 FROM ya_menu WHERE parent_id = 0 AND target_type = 'page' AND target_key = 'flows');

INSERT INTO ya_menu (parent_id, title, path, target_type, target_key, icon, sort, status)
SELECT 0, '流程', '/app/flows', 'page', 'flows', 'account_tree', 20, 1
WHERE NOT EXISTS (SELECT 1 FROM ya_menu WHERE parent_id = 0 AND target_type = 'page' AND target_key = 'flows');

-- 如果历史上误将实体归入固定模块，迁回业务数据分组。
WITH RECURSIVE fixed_tree AS (
    SELECT id FROM ya_menu WHERE parent_id = 0 AND NOT is_entity_group
    UNION
    SELECT m.id FROM ya_menu m JOIN fixed_tree t ON m.parent_id = t.id
)
INSERT INTO ya_menu (parent_id, title, target_type, icon, sort, status, is_entity_group)
SELECT 0, '业务数据', 'group', 'folder_open', 50, 1, true
WHERE (EXISTS (SELECT 1 FROM ya_entity e JOIN fixed_tree t ON t.id = e.module_id)
    OR EXISTS (SELECT 1 FROM ya_menu m JOIN fixed_tree t ON t.id = m.parent_id WHERE m.target_type = 'entity'))
  AND NOT EXISTS (SELECT 1 FROM ya_menu WHERE parent_id = 0 AND is_entity_group AND title = '业务数据');

UPDATE ya_entity e SET module_id = (
    SELECT id FROM ya_menu WHERE parent_id = 0 AND is_entity_group AND title = '业务数据' ORDER BY status DESC, id LIMIT 1
)
WHERE EXISTS (SELECT 1 FROM ya_menu m WHERE m.id = e.module_id AND m.parent_id = 0 AND NOT m.is_entity_group);

WITH RECURSIVE fixed_tree AS (
    SELECT id FROM ya_menu WHERE parent_id = 0 AND NOT is_entity_group
    UNION
    SELECT m.id FROM ya_menu m JOIN fixed_tree t ON m.parent_id = t.id
)
UPDATE ya_menu SET parent_id = (
    SELECT id FROM ya_menu WHERE parent_id = 0 AND is_entity_group AND title = '业务数据' ORDER BY status DESC, id LIMIT 1
), update_time = now()
WHERE target_type = 'entity' AND parent_id IN (SELECT id FROM fixed_tree);

-- 所有既有流程菜单统一归入固定流程模块，保留原菜单与授权记录。
UPDATE ya_menu SET parent_id = (
    SELECT id FROM ya_menu WHERE parent_id = 0 AND target_type = 'page' AND target_key = 'flows' ORDER BY id LIMIT 1
), update_time = now()
WHERE target_type = 'flow';
