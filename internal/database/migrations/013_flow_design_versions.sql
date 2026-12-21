-- 013：流程设计版本历史（保存、发布、创建、回滚时固化完整设计快照）

CREATE TABLE IF NOT EXISTS ya_flow_design_version (
    id bigserial PRIMARY KEY,
    flow_id bigint NOT NULL,
    version_no integer NOT NULL,
    source varchar(16) NOT NULL DEFAULT 'save',
    source_version_no integer NOT NULL DEFAULT 0,
    name varchar(64) NOT NULL DEFAULT '',
    icon varchar(64) NOT NULL DEFAULT '',
    description text NOT NULL DEFAULT '',
    group_id bigint NOT NULL DEFAULT 0,
    type integer NOT NULL DEFAULT 2,
    bg_color varchar(32) NOT NULL DEFAULT '#1677ff',
    form_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    fill_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    flow_json jsonb NOT NULL DEFAULT '[]'::jsonb,
    create_uid bigint NOT NULL DEFAULT 0,
    create_time timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uk_flow_design_version_no
    ON ya_flow_design_version (flow_id, version_no);
CREATE INDEX IF NOT EXISTS idx_flow_design_version_flow_time
    ON ya_flow_design_version (flow_id, version_no DESC);
