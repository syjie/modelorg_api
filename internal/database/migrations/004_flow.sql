-- 阶段 2：流程核心 8 表
-- 表单数据统一落实体表，流程表只存流程运行数据；JSON 仅用于节点配置等元数据。

CREATE TABLE IF NOT EXISTS ya_flow_definition (
    id            bigserial PRIMARY KEY,
    name          varchar(64) NOT NULL,
    api_name      varchar(64) NOT NULL UNIQUE,
    form_mode     varchar(16) NOT NULL DEFAULT 'reference', -- reference | self
    entity_id     bigint NOT NULL DEFAULT 0,
    status        int NOT NULL DEFAULT 0,                   -- 0 草稿 / 1 已发布 / 2 已下架
    version       int NOT NULL DEFAULT 0,
    icon          varchar(64) NOT NULL DEFAULT '',
    description   text NOT NULL DEFAULT '',
    settings_json jsonb,
    create_uid    bigint NOT NULL DEFAULT 0,
    update_uid    bigint NOT NULL DEFAULT 0,
    create_time   timestamptz NOT NULL DEFAULT now(),
    update_time   timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_flow_def_entity ON ya_flow_definition (entity_id);
CREATE INDEX IF NOT EXISTS idx_flow_def_status ON ya_flow_definition (status);

CREATE TABLE IF NOT EXISTS ya_flow_node (
    id                bigserial PRIMARY KEY,
    flow_id           bigint NOT NULL,
    node_key          varchar(64) NOT NULL,
    name              varchar(128) NOT NULL,
    type              varchar(16) NOT NULL,                 -- start | approval | cc | condition | end
    sort              int NOT NULL DEFAULT 0,
    approver_type     varchar(32) NOT NULL DEFAULT '',      -- user | role | dept_leader | initiator_dept_leader
    approver_ids_json jsonb,
    condition_json    jsonb,
    settings_json     jsonb,
    create_time       timestamptz NOT NULL DEFAULT now(),
    update_time       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (flow_id, node_key)
);

CREATE INDEX IF NOT EXISTS idx_flow_node_flow_sort ON ya_flow_node (flow_id, sort);

CREATE TABLE IF NOT EXISTS ya_flow_instance (
    id                bigserial PRIMARY KEY,
    flow_id           bigint NOT NULL,
    entity_id         bigint NOT NULL DEFAULT 0,
    record_id         bigint NOT NULL DEFAULT 0,
    title             varchar(255) NOT NULL DEFAULT '',
    status            int NOT NULL DEFAULT 0,               -- 0 草稿 / 1 审批中 / 2 已通过 / 3 退审 / 4 已关闭
    current_node_key  varchar(64) NOT NULL DEFAULT '',
    applicant_uid     bigint NOT NULL DEFAULT 0,
    applicant_dept_id bigint NOT NULL DEFAULT 0,
    paused            boolean NOT NULL DEFAULT false,
    pause_reason      varchar(255) NOT NULL DEFAULT '',
    version           int NOT NULL DEFAULT 1,
    finish_time       timestamptz,
    create_time       timestamptz NOT NULL DEFAULT now(),
    update_time       timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_flow_inst_flow ON ya_flow_instance (flow_id);
CREATE INDEX IF NOT EXISTS idx_flow_inst_entity_record ON ya_flow_instance (entity_id, record_id);
CREATE INDEX IF NOT EXISTS idx_flow_inst_applicant ON ya_flow_instance (applicant_uid);
CREATE INDEX IF NOT EXISTS idx_flow_inst_status ON ya_flow_instance (status);

CREATE TABLE IF NOT EXISTS ya_flow_task (
    id           bigserial PRIMARY KEY,
    instance_id  bigint NOT NULL,
    node_key     varchar(64) NOT NULL,
    node_name    varchar(128) NOT NULL DEFAULT '',
    assignee_uid bigint NOT NULL DEFAULT 0,
    status       int NOT NULL DEFAULT 0,                    -- 0 待处理 / 1 等待 / 2 通过 / 3 驳回 / 4 转办
    comment      text NOT NULL DEFAULT '',
    due_time     timestamptz,
    urged_count  int NOT NULL DEFAULT 0,
    is_current   boolean NOT NULL DEFAULT false,
    handle_time  timestamptz,
    version      int NOT NULL DEFAULT 1,
    create_time  timestamptz NOT NULL DEFAULT now(),
    update_time  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_flow_task_instance ON ya_flow_task (instance_id);
CREATE INDEX IF NOT EXISTS idx_flow_task_assignee ON ya_flow_task (assignee_uid, status, is_current);
CREATE INDEX IF NOT EXISTS idx_flow_task_node ON ya_flow_task (instance_id, node_key, version);

CREATE TABLE IF NOT EXISTS ya_flow_comment (
    id          bigserial PRIMARY KEY,
    instance_id bigint NOT NULL,
    task_id     bigint NOT NULL DEFAULT 0,
    node_key    varchar(64) NOT NULL DEFAULT '',
    uid         bigint NOT NULL DEFAULT 0,
    action      varchar(16) NOT NULL,                       -- approve | reject | comment | transfer | resubmit | withdraw | close
    content     text NOT NULL DEFAULT '',
    create_time timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_flow_comment_instance ON ya_flow_comment (instance_id);

CREATE TABLE IF NOT EXISTS ya_flow_cc (
    id          bigserial PRIMARY KEY,
    instance_id bigint NOT NULL,
    node_key    varchar(64) NOT NULL DEFAULT '',
    uid         bigint NOT NULL DEFAULT 0,
    is_read     boolean NOT NULL DEFAULT false,
    read_time   timestamptz,
    version     int NOT NULL DEFAULT 1,
    create_time timestamptz NOT NULL DEFAULT now(),
    UNIQUE (instance_id, node_key, uid, version)
);

CREATE INDEX IF NOT EXISTS idx_flow_cc_instance ON ya_flow_cc (instance_id);
CREATE INDEX IF NOT EXISTS idx_flow_cc_uid ON ya_flow_cc (uid, is_read);

CREATE TABLE IF NOT EXISTS ya_flow_log (
    id          bigserial PRIMARY KEY,
    instance_id bigint NOT NULL,
    action      varchar(32) NOT NULL,
    node_key    varchar(64) NOT NULL DEFAULT '',
    uid         bigint NOT NULL DEFAULT 0,
    content     text NOT NULL DEFAULT '',
    create_time timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_flow_log_instance ON ya_flow_log (instance_id);

CREATE TABLE IF NOT EXISTS ya_flow_writeback (
    id          bigserial PRIMARY KEY,
    instance_id bigint NOT NULL,
    entity_id   bigint NOT NULL DEFAULT 0,
    record_id   bigint NOT NULL DEFAULT 0,
    event       varchar(16) NOT NULL,                       -- submit | approve | reject | withdraw | close
    version     int NOT NULL DEFAULT 1,
    status      int NOT NULL DEFAULT 0,
    create_time timestamptz NOT NULL DEFAULT now(),
    UNIQUE (instance_id, event, version)
);

CREATE INDEX IF NOT EXISTS idx_flow_writeback_instance ON ya_flow_writeback (instance_id);

-- 部门负责人（dept_leader / initiator_dept_leader 审批人解析）
ALTER TABLE ya_dept ADD COLUMN IF NOT EXISTS leader_uid bigint NOT NULL DEFAULT 0;
