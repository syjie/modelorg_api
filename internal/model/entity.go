package model

import "time"

// 实体生命周期状态。
const (
	EntityStatusDraft     = 0
	EntityStatusPublished = 1
	EntityStatusOffline   = 2
)

// 记录级权限模式。
const (
	AclModePrivate = "private"
	AclModeDept    = "dept"
	AclModeAll     = "all"
)

// Entity 实体元数据（一实体一物理表 ya_entity_{api_name}）。
type Entity struct {
	ID                 int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	ModuleID           int64      `gorm:"not null;default:0;index" json:"module_id"`
	Name               string     `gorm:"size:64;not null" json:"name"`
	APIName            string     `gorm:"size:64;not null;uniqueIndex" json:"api_name"`
	TitleField         string     `gorm:"size:64;not null;default:title" json:"title_field"`
	AclMode            string     `gorm:"size:16;not null;default:all" json:"acl_mode"`
	AclUIDJSON         []int64    `gorm:"type:jsonb;serializer:json" json:"acl_uid_json"`
	FieldAclEnabled    bool       `gorm:"not null;default:false" json:"field_acl_enabled"`
	DesignRevision     int64      `gorm:"not null;default:0" json:"design_revision"`
	PublishedVersionID *int64     `json:"published_version_id,omitempty"`
	OwnerEntityID      *int64     `json:"owner_entity_id,omitempty"`
	OwnerFieldCode     string     `json:"owner_field_code,omitempty"`
	Status             int        `gorm:"not null;default:0" json:"status"`
	Version            int        `gorm:"not null;default:0" json:"version"`
	LabelsJSON         JSONObject `gorm:"type:jsonb" json:"labels_json"`
	IsSystem           bool       `gorm:"not null;default:false" json:"is_system"`
	Remark             string     `gorm:"size:255;not null" json:"remark"`
	CreateUID          int64      `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID          int64      `gorm:"not null;default:0" json:"update_uid"`
	CreateTime         time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime         time.Time  `gorm:"autoUpdateTime" json:"update_time"`
}

func (Entity) TableName() string { return "ya_entity" }

// EntityField 字段定义（每行一个字段 → 物理表一真实列）。
type EntityField struct {
	ID            int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID      int64      `gorm:"not null;index" json:"entity_id"`
	Field         string     `gorm:"size:64;not null" json:"field"`
	Type          string     `gorm:"size:32;not null" json:"type"`
	Label         string     `gorm:"size:128;not null" json:"label"`
	ValidateJSON  JSONObject `gorm:"type:jsonb" json:"validate_json"`
	OptionsJSON   JSONArray  `gorm:"type:jsonb" json:"options_json"`
	PropsJSON     JSONObject `gorm:"type:jsonb" json:"props_json"`
	FormulaJSON   JSONObject `gorm:"column:formula_json;type:jsonb" json:"formula_json"`
	DefaultSource string     `gorm:"size:32;not null" json:"default_source"`
	Sort          int        `gorm:"not null;default:0" json:"sort"`
	Status        int        `gorm:"not null;default:1" json:"status"` // 1 启用 / 0 停用
	LabelsJSON    JSONObject `gorm:"type:jsonb" json:"labels_json"`
	IsSystem      bool       `gorm:"not null;default:false" json:"is_system"`
	CreateUID     int64      `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID     int64      `gorm:"not null;default:0" json:"update_uid"`
	CreateTime    time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime    time.Time  `gorm:"autoUpdateTime" json:"update_time"`
}

func (EntityField) TableName() string { return "ya_entity_field" }

const (
	FieldStatusDisabled = 0
	FieldStatusEnabled  = 1
)

// EntityRelation 实体间关系配置（lookup / master_detail）。
type EntityRelation struct {
	ID                  int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID            int64      `gorm:"not null;index" json:"entity_id"`
	Type                string     `gorm:"size:16;not null" json:"type"`
	FieldID             int64      `gorm:"not null;default:0" json:"field_id"`
	TargetEntityID      int64      `gorm:"not null" json:"target_entity_id"`
	RelationName        string     `gorm:"size:64;not null" json:"relation_name"`
	InverseRelationName string     `gorm:"size:64;not null" json:"inverse_relation_name"`
	CascadeDelete       bool       `gorm:"not null;default:false" json:"cascade_delete"`
	FieldFiltersJSON    JSONObject `gorm:"type:jsonb" json:"field_filters_json"`
	DisplayFieldsJSON   []string   `gorm:"type:jsonb;serializer:json" json:"display_fields_json"`
	TitleField          string     `gorm:"size:64;not null;default:title" json:"title_field"`
	SortJSON            JSONObject `gorm:"type:jsonb;default:(-)" json:"sort_json"`
	SubtableJSON        JSONObject `gorm:"type:jsonb;default:(-)" json:"subtable_json"`
	WritebackJSON       JSONObject `gorm:"type:jsonb" json:"writeback_json"`
	CreateTime          time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime          time.Time  `gorm:"autoUpdateTime" json:"update_time"`
}

func (EntityRelation) TableName() string { return "ya_entity_relation" }

// EntityMasterDetailOperation 记录主从聚合写入的幂等结果。
type EntityMasterDetailOperation struct {
	ID               int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID         int64      `gorm:"not null;uniqueIndex:uk_entity_master_detail_request_scoped" json:"entity_id"`
	RequestUID       int64      `gorm:"not null;uniqueIndex:uk_entity_master_detail_request_scoped" json:"request_uid"`
	ScopeType        string     `gorm:"size:32;not null;default:'';uniqueIndex:uk_entity_master_detail_request_scoped" json:"scope_type"`
	ScopeID          int64      `gorm:"not null;default:0;uniqueIndex:uk_entity_master_detail_request_scoped" json:"scope_id"`
	ScopeRef         int64      `gorm:"not null;default:0;uniqueIndex:uk_entity_master_detail_request_scoped" json:"scope_ref"`
	RequestID        string     `gorm:"size:128;not null;uniqueIndex:uk_entity_master_detail_request_scoped" json:"request_id"`
	OperationType    string     `gorm:"size:16;not null" json:"operation_type"`
	PayloadHash      string     `gorm:"size:64;not null" json:"payload_hash"`
	ParentRecordID   int64      `gorm:"not null;default:0" json:"parent_record_id"`
	ResultUpdateTime *time.Time `json:"result_update_time"`
	CreateTime       time.Time  `gorm:"autoCreateTime" json:"create_time"`
}

func (EntityMasterDetailOperation) TableName() string {
	return "ya_entity_master_detail_operation"
}

// EntityMasterDetailOperationRow 保存新建明细临时行标识到真实行标识的映射。
type EntityMasterDetailOperationRow struct {
	ID          int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	OperationID int64  `gorm:"not null;index" json:"operation_id"`
	RelationID  int64  `gorm:"not null" json:"relation_id"`
	ClientRowID string `gorm:"size:128;not null" json:"client_row_id"`
	RecordID    int64  `gorm:"not null" json:"record_id"`
}

func (EntityMasterDetailOperationRow) TableName() string {
	return "ya_entity_master_detail_operation_row"
}

// EntityLayout 布局配置（new/detail/list/mobile）。
type EntityLayout struct {
	ID                  int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID            int64      `gorm:"not null;index" json:"entity_id"`
	LayoutType          string     `gorm:"size:16;not null" json:"layout_type"`
	Name                string     `gorm:"size:64;not null" json:"name"`
	SchemaJSON          JSONObject `gorm:"type:jsonb" json:"schema_json"`
	SchemaVersion       int        `gorm:"not null;default:1" json:"schema_version"`
	BusinessTypeIDsJSON []int64    `gorm:"type:jsonb;serializer:json" json:"business_type_ids_json"`
	RoleIDsJSON         []int64    `gorm:"type:jsonb;serializer:json" json:"role_ids_json"`
	IsDefault           bool       `gorm:"not null;default:false" json:"is_default"`
	CreateUID           int64      `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID           int64      `gorm:"not null;default:0" json:"update_uid"`
	CreateTime          time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime          time.Time  `gorm:"autoUpdateTime" json:"update_time"`
}

func (EntityLayout) TableName() string { return "ya_entity_layout" }

// EntityView 是实体列表的个人或共享视图查询配置。
type EntityView struct {
	ID         int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID   int64      `gorm:"not null;index" json:"entity_id"`
	Name       string     `gorm:"size:128;not null" json:"name"`
	Scope      string     `gorm:"size:16;not null" json:"scope"`
	OwnerUID   int64      `gorm:"not null;default:0" json:"owner_uid"`
	ViewType   string     `gorm:"size:16;not null" json:"view_type"`
	ConfigJSON JSONObject `gorm:"type:jsonb" json:"config_json"`
	IsDefault  bool       `gorm:"not null;default:false" json:"is_default"`
	CreateUID  int64      `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID  int64      `gorm:"not null;default:0" json:"update_uid"`
	CreateTime time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime time.Time  `gorm:"autoUpdateTime" json:"update_time"`
}

func (EntityView) TableName() string { return "ya_entity_view" }

// EntityViewGrant 记录共享视图授予的角色。
type EntityViewGrant struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	ViewID     int64     `gorm:"not null;index" json:"view_id"`
	RoleID     int64     `gorm:"not null" json:"role_id"`
	CreateTime time.Time `gorm:"autoCreateTime" json:"create_time"`
}

func (EntityViewGrant) TableName() string { return "ya_entity_view_grant" }

// EntityTemplate 保存可复用的实体元数据选择集；不包含业务记录、运行 ID 或角色授权。
type EntityTemplate struct {
	ID             int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	Name           string     `gorm:"size:128;not null;uniqueIndex" json:"name"`
	Description    string     `gorm:"size:500;not null" json:"description"`
	SourceEntityID int64      `gorm:"not null;index" json:"source_entity_id"`
	Revision       int        `gorm:"not null;default:1" json:"revision"`
	DefinitionJSON JSONObject `gorm:"type:jsonb" json:"definition_json"`
	CreateUID      int64      `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID      int64      `gorm:"not null;default:0" json:"update_uid"`
	CreateTime     time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime     time.Time  `gorm:"autoUpdateTime" json:"update_time"`
}

func (EntityTemplate) TableName() string { return "ya_entity_template" }

// EntityAcl 实体级权限（无行 = 不限角色）。
type EntityAcl struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID   int64     `gorm:"not null;index" json:"entity_id"`
	RoleID     int64     `gorm:"not null" json:"role_id"`
	CanView    bool      `gorm:"not null;default:false" json:"can_view"`
	CanCreate  bool      `gorm:"not null;default:false" json:"can_create"`
	CanEdit    bool      `gorm:"not null;default:false" json:"can_edit"`
	CanDelete  bool      `gorm:"not null;default:false" json:"can_delete"`
	CreateTime time.Time `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime time.Time `gorm:"autoUpdateTime" json:"update_time"`
}

func (EntityAcl) TableName() string { return "ya_entity_acl" }

// EntityFieldAcl 角色字段授权；启用字段策略后未授权字段默认隐藏。
type EntityFieldAcl struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID   int64     `gorm:"not null;index" json:"entity_id"`
	RoleID     int64     `gorm:"not null;index" json:"role_id"`
	FieldID    int64     `gorm:"not null" json:"field_id"`
	Access     string    `gorm:"size:16;not null;default:hidden" json:"access"`
	CreateTime time.Time `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime time.Time `gorm:"autoUpdateTime" json:"update_time"`
}

func (EntityFieldAcl) TableName() string { return "ya_entity_field_acl" }

// EntityRule 是实体级通用规则元数据；条件与动作保存在 definition_json。
type EntityRule struct {
	ID             int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID       int64      `gorm:"not null;index" json:"entity_id"`
	RuleKey        string     `gorm:"size:64;not null" json:"rule_key"`
	Name           string     `gorm:"size:128;not null" json:"name"`
	Enabled        bool       `gorm:"not null;default:true" json:"enabled"`
	Priority       int        `gorm:"not null;default:0" json:"priority"`
	TriggerCode    string     `gorm:"size:32;not null;default:submit" json:"trigger_code"`
	DefinitionJSON JSONObject `gorm:"type:jsonb" json:"definition_json"`
	CreateUID      int64      `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID      int64      `gorm:"not null;default:0" json:"update_uid"`
	CreateTime     time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime     time.Time  `gorm:"autoUpdateTime" json:"update_time"`
}

func (EntityRule) TableName() string { return "ya_entity_rule" }

// EntityUniqueRule 是实体单字段或组合唯一约束元数据。
type EntityUniqueRule struct {
	ID             int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID       int64     `gorm:"not null;index" json:"entity_id"`
	RuleKey        string    `gorm:"size:64;not null" json:"rule_key"`
	Name           string    `gorm:"size:128;not null" json:"name"`
	FieldsJSON     []string  `gorm:"type:jsonb;serializer:json" json:"fields_json"`
	IgnoreEmpty    bool      `gorm:"not null" json:"ignore_empty"`
	IgnoreCase     bool      `gorm:"not null;default:false" json:"ignore_case"`
	IncludeDeleted bool      `gorm:"not null;default:false" json:"include_deleted"`
	Enabled        bool      `gorm:"not null;default:false" json:"enabled"`
	IndexName      string    `gorm:"size:63;not null;default:''" json:"index_name"`
	CreateUID      int64     `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID      int64     `gorm:"not null;default:0" json:"update_uid"`
	CreateTime     time.Time `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime     time.Time `gorm:"autoUpdateTime" json:"update_time"`
}

func (EntityUniqueRule) TableName() string { return "ya_entity_unique_rule" }

// EntityMaintenanceTask 是约束收紧后的分批回填任务，记录断点与审计进度。
type EntityMaintenanceTask struct {
	ID         int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID   int64      `gorm:"not null;index" json:"entity_id"`
	FieldID    int64      `gorm:"not null" json:"field_id"`
	TaskType   string     `gorm:"size:32;not null" json:"task_type"`
	Status     string     `gorm:"size:16;not null;default:pending" json:"status"`
	ConfigJSON JSONObject `gorm:"type:jsonb" json:"config_json"`
	CursorID   int64      `gorm:"not null;default:0" json:"cursor_id"`
	Total      int64      `gorm:"not null;default:0" json:"total"`
	Processed  int64      `gorm:"not null;default:0" json:"processed"`
	Failed     int64      `gorm:"not null;default:0" json:"failed"`
	Message    string     `gorm:"size:500;not null;default:''" json:"message"`
	CreateUID  int64      `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID  int64      `gorm:"not null;default:0" json:"update_uid"`
	CreateTime time.Time  `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime time.Time  `gorm:"autoUpdateTime" json:"update_time"`
}

func (EntityMaintenanceTask) TableName() string { return "ya_entity_maintenance_task" }

// EntitySerial 流水号计数（serial 字段）。
type EntitySerial struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID   int64     `gorm:"not null;index" json:"entity_id"`
	Field      string    `gorm:"size:64;not null" json:"field"`
	Year       int       `gorm:"not null;default:0" json:"year"`
	Month      int       `gorm:"not null;default:0" json:"month"`
	Day        int       `gorm:"not null;default:0" json:"day"`
	Seq        int64     `gorm:"not null;default:0" json:"seq"`
	CreateTime time.Time `gorm:"autoCreateTime" json:"create_time"`
}

func (EntitySerial) TableName() string { return "ya_entity_serial" }
