package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
)

// 字段类型白名单（实体列类型，覆盖表单设计器全部数据控件）。
var FieldTypes = []string{
	"input", "textarea", "richtext", "number", "date", "datetime", "time",
	"datetimerange", "select", "radio", "switch", "checkbox", "cascader",
	"member", "department", "region", "location", "serial",
	"dataSource", "attachment", "signature", "lookup", "masterDetail",
}

// 系统标准列：每张实体表统一携带，不允许业务字段占用。
var systemColumns = []string{
	"id", "title", "owner", "owner_dept", "status", "is_deleted", "master_id",
	"sort_no", "create_uid", "update_uid", "create_time", "update_time",
}

// displaySystemColumns are record metadata available to authorized readers.
// They are layout/view references only, not business-field definitions or writable inputs.
var displaySystemColumns = []string{"id", "create_uid", "create_time", "update_uid", "update_time"}

func isDisplaySystemColumn(name string) bool {
	for _, column := range displaySystemColumns {
		if name == column {
			return true
		}
	}
	return false
}

var (
	fieldNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)
	apiNameRE   = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)
)

var (
	ErrInvalidFieldName = errors.New("字段名不合法：小写字母开头，仅允许小写字母/数字/下划线，2-64 位")
	ErrInvalidAPIName   = errors.New("API 名称不合法：小写字母开头，仅允许小写字母/数字/下划线，2-64 位")
	ErrReservedField    = errors.New("字段名与系统标准列冲突")
	ErrInvalidFieldType = errors.New("字段类型不在白名单内")
	ErrLabelRequired    = errors.New("字段中文名（label）不能为空")
)

// EntityTableName 返回实体对应的物理表名。
func EntityTableName(apiName string) string {
	return "ya_entity_" + apiName
}

// IsValidFieldName 校验业务字段名（系统列除外）。
func IsValidFieldName(name string) error {
	if !fieldNameRE.MatchString(name) {
		return ErrInvalidFieldName
	}
	for _, c := range systemColumns {
		if name == c {
			return ErrReservedField
		}
	}
	return nil
}

// IsValidAPIName 校验实体 api_name（发布后不可改）。
func IsValidAPIName(name string) error {
	if !apiNameRE.MatchString(name) {
		return ErrInvalidAPIName
	}
	return nil
}

// IsValidFieldType 校验字段类型白名单。
func IsValidFieldType(t string) bool {
	for _, ft := range FieldTypes {
		if ft == t {
			return true
		}
	}
	return false
}

// Column 字段映射出的一个物理列。
type Column struct {
	Name  string // 列名
	DDL   string // 完整列定义（含列名）
	Index bool   // 是否需要单独索引
}

// ColumnSpecs 计算字段的物理列定义。
// location 产生两列（{field}_lng / {field}_lat），datetimerange 产生两列
// （{field}_start / {field}_end），lookup 产生 {field}_id + 索引；masterDetail
// 不产生父表列。多值字段（member/department/region/dataSource + multiple）落数组列。
func ColumnSpecs(f *model.EntityField) ([]Column, error) {
	if err := IsValidFieldName(f.Field); err != nil {
		return nil, err
	}
	if !IsValidFieldType(f.Type) {
		return nil, ErrInvalidFieldType
	}
	multi := propsBool(f.PropsJSON, "multiple")
	switch f.Type {
	case "input":
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" varchar(255) NOT NULL DEFAULT ''`, f.Field)}}, nil
	case "textarea", "richtext":
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" text`, f.Field)}}, nil
	case "number":
		p, s := numberPrecisionScale(f.PropsJSON)
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" numeric(%d,%d)`, f.Field, p, s)}}, nil
	case "date":
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" date`, f.Field)}}, nil
	case "datetime":
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" timestamptz`, f.Field)}}, nil
	case "time":
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" time`, f.Field)}}, nil
	case "datetimerange":
		return []Column{
			{Name: f.Field + "_start", DDL: fmt.Sprintf(`"%s" timestamptz`, f.Field+"_start")},
			{Name: f.Field + "_end", DDL: fmt.Sprintf(`"%s" timestamptz`, f.Field+"_end")},
		}, nil
	case "select", "radio":
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" varchar(64) NOT NULL DEFAULT ''`, f.Field)}}, nil
	case "switch":
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" boolean NOT NULL DEFAULT false`, f.Field)}}, nil
	case "checkbox":
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" varchar(64)[]`, f.Field)}}, nil
	case "cascader":
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" varchar(64)[]`, f.Field)}}, nil
	case "member", "department":
		if multi {
			return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" bigint[]`, f.Field)}}, nil
		}
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" bigint NOT NULL DEFAULT 0`, f.Field)}}, nil
	case "region":
		if multi {
			return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" varchar(64)[]`, f.Field)}}, nil
		}
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" varchar(64) NOT NULL DEFAULT ''`, f.Field)}}, nil
	case "location":
		return []Column{
			{Name: f.Field + "_lng", DDL: fmt.Sprintf(`"%s" numeric(10,6)`, f.Field+"_lng")},
			{Name: f.Field + "_lat", DDL: fmt.Sprintf(`"%s" numeric(10,6)`, f.Field+"_lat")},
		}, nil
	case "serial":
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" varchar(64) NOT NULL DEFAULT ''`, f.Field)}}, nil
	case "dataSource":
		if multi {
			return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" varchar(64)[]`, f.Field)}}, nil
		}
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" varchar(64) NOT NULL DEFAULT ''`, f.Field)}}, nil
	case "attachment":
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" bigint[]`, f.Field)}}, nil
	case "signature":
		return []Column{{Name: f.Field, DDL: fmt.Sprintf(`"%s" bigint`, f.Field)}}, nil
	case "lookup":
		return []Column{{Name: f.Field + "_id", DDL: fmt.Sprintf(`"%s" bigint NOT NULL DEFAULT 0`, f.Field+"_id"), Index: true}}, nil
	case "masterDetail":
		return nil, nil
	default:
		return nil, ErrInvalidFieldType
	}
}

// ColumnSignature 返回字段的列签名，用于判断已发布后类型/多值变更。
func ColumnSignature(f *model.EntityField) string {
	cols, err := ColumnSpecs(f)
	if err != nil {
		return ""
	}
	out := ""
	for _, c := range cols {
		out += c.DDL + ";"
	}
	return out
}

// numberPrecisionScale 读取 number 精度/小数位，默认 NUMERIC(16,2)。
func numberPrecisionScale(props map[string]any) (int, int) {
	p, s := 16, 2
	if v, ok := props["precision"]; ok {
		if n, err := toInt(v); err == nil && n >= 1 && n <= 38 {
			p = n
		}
	}
	if v, ok := props["scale"]; ok {
		if n, err := toInt(v); err == nil && n >= 0 && n <= p {
			s = n
		}
	}
	return p, s
}

func propsBool(props map[string]any, key string) bool {
	if props == nil {
		return false
	}
	b, _ := props[key].(bool)
	return b
}

func propsString(props map[string]any, key, def string) string {
	if props == nil {
		return def
	}
	if s, ok := props[key].(string); ok {
		return s
	}
	return def
}

func toInt(v any) (int, error) {
	switch x := v.(type) {
	case int:
		return x, nil
	case int64:
		return int(x), nil
	case float64:
		return int(x), nil
	case json.Number:
		n, err := strconv.ParseInt(strings.TrimSpace(x.String()), 10, 64)
		if err != nil {
			return 0, err
		}
		return int(n), nil
	case string:
		return strconv.Atoi(x)
	default:
		return 0, fmt.Errorf("not a number: %v", v)
	}
}

// 默认值来源（default_source）。
const (
	DefaultSourceFixed      = "fixed"
	DefaultSourceUser       = "user"
	DefaultSourceDept       = "dept"
	DefaultSourceFillerDept = "filler_dept"
	DefaultSourceDate       = "date"
	DefaultSourceDatePrev   = "date_prev"
	DefaultSourceDateNext   = "date_next"
	DefaultSourceTime       = "time"
	DefaultSourceDatetime   = "datetime"
)

// NormalizeDefaultSource 统一默认值来源的内部编码，并兼容参考项目的中文口径。
func NormalizeDefaultSource(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "无", "none":
		return "", true
	case "fixed", "custom", "固定值", "自定义", "特定日期":
		return DefaultSourceFixed, true
	case "user", "current_user", "filler", "当前用户", "填单人":
		return DefaultSourceUser, true
	case "dept", "current_dept", "当前部门":
		return DefaultSourceDept, true
	case "filler_dept", "填单人部门":
		return DefaultSourceFillerDept, true
	case "date", "current_date", "当前日期", "填写当天":
		return DefaultSourceDate, true
	case "date_prev", "current_date_prev", "填写前一天":
		return DefaultSourceDatePrev, true
	case "date_next", "current_date_next", "填写后一天":
		return DefaultSourceDateNext, true
	case "time", "current_time", "当前时间", "当天时间":
		return DefaultSourceTime, true
	case "datetime", "current_datetime", "当前日期时间", "填写当时", "提单时间":
		return DefaultSourceDatetime, true
	default:
		return "", false
	}
}

// ResolveFixedDefaultValue 读取固定默认值，优先实体字段默认值 default_value，
// 兼容参考项目 customDefaultValue 与旧字段 defaultValue。
func ResolveFixedDefaultValue(props map[string]any) (any, bool) {
	if props == nil {
		return nil, false
	}
	for _, key := range []string{"default_value", "customDefaultValue", "defaultValue"} {
		if value, exists := props[key]; exists {
			return value, true
		}
	}
	return nil, false
}

// ComputeDefault 计算字段默认值；无默认值返回 nil。
func ComputeDefault(f *model.EntityField, uid, deptID int64) any {
	return ComputeDefaultAt(f, uid, deptID, apptime.Now())
}

// ComputeDefaultAt 使用固定业务时间计算字段默认值。
func ComputeDefaultAt(f *model.EntityField, uid, deptID int64, now time.Time) any {
	source, ok := NormalizeDefaultSource(f.DefaultSource)
	if !ok {
		return nil
	}
	switch source {
	case DefaultSourceFixed:
		if value, exists := ResolveFixedDefaultValue(f.PropsJSON); exists {
			return value
		}
		return nil
	case DefaultSourceUser:
		return defaultIDValue(f, uid)
	case DefaultSourceDept, DefaultSourceFillerDept:
		return defaultIDValue(f, deptID)
	case DefaultSourceDate:
		return temporalDateAnchor(*f, now.In(apptime.Location))
	case DefaultSourceDatePrev:
		return temporalDateAnchor(*f, now.In(apptime.Location).AddDate(0, 0, -1))
	case DefaultSourceDateNext:
		return temporalDateAnchor(*f, now.In(apptime.Location).AddDate(0, 0, 1))
	case DefaultSourceTime:
		return now.In(apptime.Location).Format("15:04:05")
	case DefaultSourceDatetime:
		return now.In(apptime.Location)
	default:
		return nil
	}
}

func defaultIDValue(f *model.EntityField, id int64) any {
	if id <= 0 {
		return nil
	}
	if (f.Type == "member" || f.Type == "department") && propsBool(f.PropsJSON, "multiple") {
		return []int64{id}
	}
	return id
}
