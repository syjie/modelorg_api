-- 旧版“实体”入口转换为可配置的业务模块，保留原 ID、子菜单及角色授权。
UPDATE ya_menu SET title = '业务数据', update_time = now()
WHERE parent_id = 0 AND target_type = 'group' AND title = '实体';

-- 历史一级实体菜单移入业务模块，保留实体菜单 ID 和授权。
INSERT INTO ya_menu (parent_id, title, target_type, icon, sort, status)
SELECT 0, '业务数据', 'group', 'folder_open', 50, 1
WHERE EXISTS (SELECT 1 FROM ya_menu WHERE parent_id = 0 AND target_type = 'entity')
  AND NOT EXISTS (SELECT 1 FROM ya_menu WHERE parent_id = 0 AND target_type = 'group' AND title = '业务数据');

UPDATE ya_menu SET parent_id = (
    SELECT id FROM ya_menu WHERE parent_id = 0 AND target_type = 'group' AND title = '业务数据'
    ORDER BY status DESC, id LIMIT 1
), update_time = now()
WHERE parent_id = 0 AND target_type = 'entity';

-- 个人设置作为可配置的内置模块；账号菜单仍提供个人设置入口。
INSERT INTO ya_menu (parent_id, title, path, target_type, target_key, icon, sort, status)
SELECT 0, '个人设置', '/app/settings', 'page', 'settings', 'settings', 90, 1
WHERE NOT EXISTS (SELECT 1 FROM ya_menu WHERE target_type = 'page' AND target_key = 'settings');
