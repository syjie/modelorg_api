-- 012：菜单结构化目标（group/page/entity/flow），路径由后端派生

ALTER TABLE ya_menu ADD COLUMN IF NOT EXISTS target_type varchar(16) NOT NULL DEFAULT 'group';
ALTER TABLE ya_menu ADD COLUMN IF NOT EXISTS target_id bigint NOT NULL DEFAULT 0;
ALTER TABLE ya_menu ADD COLUMN IF NOT EXISTS target_key varchar(64) NOT NULL DEFAULT '';

-- 现有内置页面迁移为稳定 page 标识，路由由后端派生。
UPDATE ya_menu
SET target_type = 'page', target_id = 0, target_key = 'workbench', path = '/app', update_time = now()
WHERE path = '/' AND target_type = 'group' AND target_key = '';

UPDATE ya_menu
SET target_type = 'page', target_id = 0, target_key = 'tasks', path = '/app/tasks', update_time = now()
WHERE path = '/tasks' AND target_type = 'group' AND target_key = '';

UPDATE ya_menu
SET target_type = 'page', target_id = 0, target_key = 'messages', path = '/app/messages', update_time = now()
WHERE path = '/messages' AND target_type = 'group' AND target_key = '';

UPDATE ya_menu
SET target_type = 'page', target_id = 0, target_key = 'settings', path = '/app/settings', update_time = now()
WHERE path = '/settings' AND target_type = 'group' AND target_key = '';

-- 通用实体/流程入口无法推断具体对象，保留为分组并维持原角色授权。
UPDATE ya_menu
SET target_type = 'group', target_id = 0, target_key = '', path = '', update_time = now()
WHERE path IN ('/entity', '/flows');

-- 旧系统管理菜单已由管理端固定导航承接，停用隐藏但保留授权数据。
UPDATE ya_menu
SET target_type = 'group', target_id = 0, target_key = '', path = '', status = 0, update_time = now()
WHERE path = '/system' OR path LIKE '/system/%';

-- 其他历史自定义路径不再允许直接生效，保留记录并隐藏，待管理员重新绑定结构化目标。
UPDATE ya_menu
SET target_type = 'group', target_id = 0, target_key = '', path = '', status = 0, update_time = now()
WHERE target_type = 'group' AND path <> '';
