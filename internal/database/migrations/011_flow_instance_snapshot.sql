-- 流程实例运行快照：发起时固化设计态元数据，后续修改流程设计不影响已发起实例。

ALTER TABLE ya_flow_instance ADD COLUMN IF NOT EXISTS form_snapshot_json jsonb;
ALTER TABLE ya_flow_instance ADD COLUMN IF NOT EXISTS fill_snapshot_json jsonb;
ALTER TABLE ya_flow_instance ADD COLUMN IF NOT EXISTS flow_snapshot_json jsonb;
ALTER TABLE ya_flow_instance ADD COLUMN IF NOT EXISTS nodes_snapshot_json jsonb;
