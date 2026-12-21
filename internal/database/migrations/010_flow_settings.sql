-- 流程设置重做：基础元数据 + 设计态 form_json / fill_json / flow_json + 节点完整属性
-- 说明：JSON 仅存流程与表单设计元数据，业务单据数据继续写实体物理表。

ALTER TABLE ya_flow_definition ADD COLUMN IF NOT EXISTS group_id bigint NOT NULL DEFAULT 0;
ALTER TABLE ya_flow_definition ADD COLUMN IF NOT EXISTS type int NOT NULL DEFAULT 2;
ALTER TABLE ya_flow_definition ADD COLUMN IF NOT EXISTS bg_color varchar(32) NOT NULL DEFAULT '#1677ff';
ALTER TABLE ya_flow_definition ADD COLUMN IF NOT EXISTS form_json jsonb;
ALTER TABLE ya_flow_definition ADD COLUMN IF NOT EXISTS fill_json jsonb;
ALTER TABLE ya_flow_definition ADD COLUMN IF NOT EXISTS flow_json jsonb;

CREATE INDEX IF NOT EXISTS idx_flow_def_group ON ya_flow_definition (group_id);
CREATE INDEX IF NOT EXISTS idx_flow_def_type ON ya_flow_definition (type);

ALTER TABLE ya_flow_node ADD COLUMN IF NOT EXISTS node_type_num int NOT NULL DEFAULT 0;
ALTER TABLE ya_flow_node ADD COLUMN IF NOT EXISTS node_property_json jsonb;
ALTER TABLE ya_flow_node ADD COLUMN IF NOT EXISTS edge_json jsonb;
