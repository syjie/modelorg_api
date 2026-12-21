-- 流程后台任务：超时提醒标记（同一任务只提醒一次）

ALTER TABLE ya_flow_task ADD COLUMN IF NOT EXISTS timeout_notified boolean NOT NULL DEFAULT false;
