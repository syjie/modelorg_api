UPDATE ya_entity_relation
SET type = 'master_detail'
WHERE type IN ('masterDetail', 'subform');
