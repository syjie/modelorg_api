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
	ID         int64          `gorm:"primaryKey;autoIncrement" json:"id"`
	Name       string         `gorm:"size:64;not null" json:"name"`
	APIName    string         `gorm:"size:64;not null;uniqueIndex" json:"api_name"`
	TitleField string         `gorm:"size:64;not null;default:title" json:"title_field"`
	AclMode    string         `gorm:"size:16;not null;default:all" json:"acl_mode"`
	AclUIDJSON []int64        `gorm:"type:jsonb;serializer:json" json:"acl_uid_json"`
	Status     int            `gorm:"not null;default:0" json:"status"`
	Version    int            `gorm:"not null;default:0" json:"version"`
	LabelsJSON map[string]any `gorm:"type:jsonb;serializer:json" json:"labels_json"`
	IsSystem   bool           `gorm:"not null;default:false" json:"is_system"`
	Remark     string         `gorm:"size:255;not null" json:"remark"`
	CreateUID  int64          `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID  int64          `gorm:"not null;default:0" json:"update_uid"`
	CreateTime time.Time      `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime time.Time      `gorm:"autoUpdateTime" json:"update_time"`
}

func (Entity) TableName() string { return "ya_entity" }

// EntityField 字段定义（每行一个字段 → 物理表一真实列）。
type EntityField struct {
	ID            int64            `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID      int64            `gorm:"not null;index" json:"entity_id"`
	Field         string           `gorm:"size:64;not null" json:"field"`
	Type          string           `gorm:"size:32;not null" json:"type"`
	Label         string           `gorm:"size:128;not null" json:"label"`
	ValidateJSON  map[string]any   `gorm:"type:jsonb;serializer:json" json:"validate_json"`
	OptionsJSON   []map[string]any `gorm:"type:jsonb;serializer:json" json:"options_json"`
	PropsJSON     map[string]any   `gorm:"type:jsonb;serializer:json" json:"props_json"`
	DefaultSource string           `gorm:"size:32;not null" json:"default_source"`
	Sort          int              `gorm:"not null;default:0" json:"sort"`
	Status        int              `gorm:"not null;default:1" json:"status"` // 1 启用 / 0 停用
	LabelsJSON    map[string]any   `gorm:"type:jsonb;serializer:json" json:"labels_json"`
	IsSystem      bool             `gorm:"not null;default:false" json:"is_system"`
	CreateUID     int64            `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID     int64            `gorm:"not null;default:0" json:"update_uid"`
	CreateTime    time.Time        `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime    time.Time        `gorm:"autoUpdateTime" json:"update_time"`
}

func (EntityField) TableName() string { return "ya_entity_field" }

const (
	FieldStatusDisabled = 0
	FieldStatusEnabled  = 1
)

// EntityRelation 实体间关系配置（lookup / master_detail）。
type EntityRelation struct {
	ID                  int64          `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID            int64          `gorm:"not null;index" json:"entity_id"`
	Type                string         `gorm:"size:16;not null" json:"type"`
	FieldID             int64          `gorm:"not null;default:0" json:"field_id"`
	TargetEntityID      int64          `gorm:"not null" json:"target_entity_id"`
	RelationName        string         `gorm:"size:64;not null" json:"relation_name"`
	InverseRelationName string         `gorm:"size:64;not null" json:"inverse_relation_name"`
	CascadeDelete       bool           `gorm:"not null;default:false" json:"cascade_delete"`
	FieldFiltersJSON    map[string]any `gorm:"type:jsonb;serializer:json" json:"field_filters_json"`
	DisplayFieldsJSON   []string       `gorm:"type:jsonb;serializer:json" json:"display_fields_json"`
	TitleField          string         `gorm:"size:64;not null;default:title" json:"title_field"`
	WritebackJSON       map[string]any `gorm:"type:jsonb;serializer:json" json:"writeback_json"`
	CreateTime          time.Time      `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime          time.Time      `gorm:"autoUpdateTime" json:"update_time"`
}

func (EntityRelation) TableName() string { return "ya_entity_relation" }

// EntityLayout 布局配置（new/detail/list/mobile）。
type EntityLayout struct {
	ID                  int64          `gorm:"primaryKey;autoIncrement" json:"id"`
	EntityID            int64          `gorm:"not null;index" json:"entity_id"`
	LayoutType          string         `gorm:"size:16;not null" json:"layout_type"`
	Name                string         `gorm:"size:64;not null" json:"name"`
	SchemaJSON          map[string]any `gorm:"type:jsonb;serializer:json" json:"schema_json"`
	SchemaVersion       int            `gorm:"not null;default:1" json:"schema_version"`
	BusinessTypeIDsJSON []int64        `gorm:"type:jsonb;serializer:json" json:"business_type_ids_json"`
	RoleIDsJSON         []int64        `gorm:"type:jsonb;serializer:json" json:"role_ids_json"`
	IsDefault           bool           `gorm:"not null;default:false" json:"is_default"`
	CreateUID           int64          `gorm:"not null;default:0" json:"create_uid"`
	UpdateUID           int64          `gorm:"not null;default:0" json:"update_uid"`
	CreateTime          time.Time      `gorm:"autoCreateTime" json:"create_time"`
	UpdateTime          time.Time      `gorm:"autoUpdateTime" json:"update_time"`
}

func (EntityLayout) TableName() string { return "ya_entity_layout" }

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
