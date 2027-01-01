-- 实体的业务分组独立于菜单是否启用或存在。
ALTER TABLE ya_entity ADD COLUMN IF NOT EXISTS module_id bigint NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_entity_module_id ON ya_entity (module_id);

-- 一次性沿现有实体菜单回填所属一级模块，保留菜单及角色授权。
WITH RECURSIVE module_tree AS (
    SELECT id, id AS module_id, ARRAY[id] AS visited
    FROM ya_menu WHERE parent_id = 0 AND target_type = 'group'
    UNION ALL
    SELECT m.id, t.module_id, t.visited || m.id
    FROM ya_menu m JOIN module_tree t ON m.parent_id = t.id
    WHERE NOT m.id = ANY(t.visited)
), entity_modules AS (
    SELECT DISTINCT ON (m.target_id) m.target_id, t.module_id
    FROM ya_menu m JOIN module_tree t ON t.id = m.id
    WHERE m.target_type = 'entity'
    ORDER BY m.target_id, m.status DESC, m.id
)
UPDATE ya_entity e SET module_id = m.module_id
FROM entity_modules m
WHERE e.id = m.target_id AND e.module_id = 0 AND e.is_system = false AND e.owner_entity_id IS NULL;
