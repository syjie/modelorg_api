-- 阶段 0 收口：系统管理初始菜单（幂等）

INSERT INTO ya_menu (parent_id, title, path, icon, sort, status)
SELECT 0, '流程', '/flows', 'flow', 10, 1
WHERE NOT EXISTS (SELECT 1 FROM ya_menu WHERE path = '/flows');

INSERT INTO ya_menu (parent_id, title, path, icon, sort, status)
SELECT 0, '待办', '/tasks', 'check', 20, 1
WHERE NOT EXISTS (SELECT 1 FROM ya_menu WHERE path = '/tasks');

INSERT INTO ya_menu (parent_id, title, path, icon, sort, status)
SELECT 0, '消息', '/messages', 'message', 30, 1
WHERE NOT EXISTS (SELECT 1 FROM ya_menu WHERE path = '/messages');

INSERT INTO ya_menu (parent_id, title, path, icon, sort, status)
SELECT 0, '实体', '/entity', 'database', 40, 1
WHERE NOT EXISTS (SELECT 1 FROM ya_menu WHERE path = '/entity');

INSERT INTO ya_menu (parent_id, title, path, icon, sort, status)
SELECT 0, '系统管理', '/system', 'setting', 50, 1
WHERE NOT EXISTS (SELECT 1 FROM ya_menu WHERE path = '/system');
