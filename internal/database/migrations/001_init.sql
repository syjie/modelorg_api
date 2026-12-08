-- 阶段 0：用户/部门/角色/菜单/审计
CREATE TABLE IF NOT EXISTS ya_dept (
    id          bigserial PRIMARY KEY,
    name        varchar(64) NOT NULL,
    parent_id   bigint NOT NULL DEFAULT 0,
    sort        int NOT NULL DEFAULT 0,
    status      int NOT NULL DEFAULT 1,
    create_time timestamptz NOT NULL DEFAULT now(),
    update_time timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS ya_role (
    id          bigserial PRIMARY KEY,
    name        varchar(64) NOT NULL,
    code        varchar(64) NOT NULL UNIQUE,
    status      int NOT NULL DEFAULT 1,
    create_time timestamptz NOT NULL DEFAULT now(),
    update_time timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS ya_menu (
    id          bigserial PRIMARY KEY,
    parent_id   bigint NOT NULL DEFAULT 0,
    title       varchar(64) NOT NULL,
    path        varchar(128) NOT NULL DEFAULT '',
    icon        varchar(64) NOT NULL DEFAULT '',
    sort        int NOT NULL DEFAULT 0,
    status      int NOT NULL DEFAULT 1,
    create_time timestamptz NOT NULL DEFAULT now(),
    update_time timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS ya_user (
    id            bigserial PRIMARY KEY,
    username      varchar(64) NOT NULL UNIQUE,
    nickname      varchar(64) NOT NULL,
    password_hash varchar(255) NOT NULL,
    dept_id       bigint NOT NULL DEFAULT 0,
    status        int NOT NULL DEFAULT 1,
    is_super      boolean NOT NULL DEFAULT false,
    create_time   timestamptz NOT NULL DEFAULT now(),
    update_time   timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_user_dept ON ya_user (dept_id);

CREATE TABLE IF NOT EXISTS ya_user_role (
    id      bigserial PRIMARY KEY,
    user_id bigint NOT NULL,
    role_id bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_user_role_user ON ya_user_role (user_id);
CREATE INDEX IF NOT EXISTS idx_user_role_role ON ya_user_role (role_id);

CREATE TABLE IF NOT EXISTS ya_role_menu (
    id      bigserial PRIMARY KEY,
    role_id bigint NOT NULL,
    menu_id bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_role_menu_role ON ya_role_menu (role_id);
CREATE INDEX IF NOT EXISTS idx_role_menu_menu ON ya_role_menu (menu_id);

CREATE TABLE IF NOT EXISTS ya_system_log (
    id          bigserial PRIMARY KEY,
    table_name  varchar(64) NOT NULL,
    pk_id       bigint NOT NULL DEFAULT 0,
    event       varchar(16) NOT NULL,
    field       varchar(128) NOT NULL DEFAULT '',
    old_value   text,
    new_value   text,
    create_uid  bigint NOT NULL DEFAULT 0,
    create_time timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_system_log_table ON ya_system_log (table_name, pk_id);
CREATE INDEX IF NOT EXISTS idx_system_log_uid ON ya_system_log (create_uid);
