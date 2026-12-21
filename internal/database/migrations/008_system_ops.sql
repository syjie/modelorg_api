-- 008：审计日志菜单与首次登录强制改密

ALTER TABLE ya_user ADD COLUMN IF NOT EXISTS must_change_password boolean NOT NULL DEFAULT false;

INSERT INTO ya_menu (parent_id, title, path, icon, sort, status)
SELECT p.id, '日志管理', '/system/logs', 'history', 50, 1
FROM ya_menu p
WHERE p.path = '/system'
  AND NOT EXISTS (SELECT 1 FROM ya_menu WHERE path = '/system/logs');
