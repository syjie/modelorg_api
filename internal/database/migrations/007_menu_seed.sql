-- 007：工作台与系统管理子菜单（幂等）

INSERT INTO ya_menu (parent_id, title, path, icon, sort, status)
SELECT 0, '工作台', '/', 'home', 0, 1
WHERE NOT EXISTS (SELECT 1 FROM ya_menu WHERE path = '/');

UPDATE ya_menu SET icon = 'account_tree', sort = 20, update_time = now()
WHERE path = '/flows' AND icon IN ('flow', '');

UPDATE ya_menu SET icon = 'task_alt', sort = 30, update_time = now()
WHERE path = '/tasks' AND icon IN ('check', '');

UPDATE ya_menu SET icon = 'notifications', sort = 40, update_time = now()
WHERE path = '/messages' AND icon IN ('message', '');

UPDATE ya_menu SET icon = 'folder_open', sort = 50, update_time = now()
WHERE path = '/entity' AND icon IN ('database', '');

UPDATE ya_menu SET icon = 'settings', sort = 90, update_time = now()
WHERE path = '/system' AND icon IN ('setting', '');

INSERT INTO ya_menu (parent_id, title, path, icon, sort, status)
SELECT p.id, '用户管理', '/system/users', 'person', 10, 1
FROM ya_menu p
WHERE p.path = '/system'
  AND NOT EXISTS (SELECT 1 FROM ya_menu WHERE path = '/system/users');

INSERT INTO ya_menu (parent_id, title, path, icon, sort, status)
SELECT p.id, '部门管理', '/system/depts', 'groups', 20, 1
FROM ya_menu p
WHERE p.path = '/system'
  AND NOT EXISTS (SELECT 1 FROM ya_menu WHERE path = '/system/depts');

INSERT INTO ya_menu (parent_id, title, path, icon, sort, status)
SELECT p.id, '角色管理', '/system/roles', 'lock', 30, 1
FROM ya_menu p
WHERE p.path = '/system'
  AND NOT EXISTS (SELECT 1 FROM ya_menu WHERE path = '/system/roles');

INSERT INTO ya_menu (parent_id, title, path, icon, sort, status)
SELECT p.id, '菜单管理', '/system/menus', 'menu_open', 40, 1
FROM ya_menu p
WHERE p.path = '/system'
  AND NOT EXISTS (SELECT 1 FROM ya_menu WHERE path = '/system/menus');
