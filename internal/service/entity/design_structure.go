package entity

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// checkPreparedDesignStructure checks the deployed schema without performing DDL.
func checkPreparedDesignStructure(tx *gorm.DB, next *DesignSnapshot, plan *DesignPlan, initial bool) error {
	table := EntityTableName(next.Entity.APIName)
	fields := enabledFields(next.Fields)
	if !tx.Migrator().HasTable(table) {
		ddl, indexes, err := createTableSQL(next.Entity, fields)
		if err != nil {
			plan.add("structure", "", "无法生成结构迁移："+err.Error(), true)
			return nil
		}
		plan.DDL = append(plan.DDL, ddl)
		plan.DDL = append(plan.DDL, indexes...)
		plan.add("structure", "", "等待结构准备：缺少物理表 "+table, true)
		return nil
	}

	types, err := tx.Migrator().ColumnTypes(table)
	if err != nil {
		return err
	}
	byName := make(map[string]gorm.ColumnType, len(types))
	for _, column := range types {
		byName[column.Name()] = column
	}
	for _, name := range systemColumns {
		if byName[name] == nil {
			plan.add("structure", name, "等待结构准备：缺少系统列 "+name, true)
		}
	}
	for _, field := range fields {
		if field.IsSystem {
			continue
		}
		columns, err := ColumnSpecs(&field)
		if err != nil {
			plan.add("incompatible", field.Field, err.Error(), true)
			continue
		}
		for _, column := range columns {
			actual := byName[column.Name]
			if actual == nil {
				plan.DDL = append(plan.DDL, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s", table, column.DDL))
				plan.add("structure", field.Field, "等待结构准备：缺少物理列 "+column.Name, true)
				continue
			}
			if !preparedColumnMatches(actual, column) {
				plan.add("structure", field.Field, "等待结构准备：物理列类型与设计不一致 "+column.Name, true)
			}
			if column.Index {
				index := fmt.Sprintf("idx_e%d_%s", next.Entity.ID, field.Field)
				if len(index) > 63 {
					index = index[:63]
				}
				if !tx.Migrator().HasIndex(table, index) {
					plan.DDL = append(plan.DDL, lookupIndexSQL(next.Entity, field))
					plan.add("structure", field.Field, "等待结构准备：缺少关联索引 "+index, true)
				}
			}
		}
	}
	if initial {
		// A first release cannot claim an existing table containing records.
		if byName["id"] != nil && byName["is_deleted"] != nil {
			var count int64
			if err := tx.Table(table).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				plan.add("structure", "", "首版实体物理表必须为空", true)
			}
		}
	}
	return nil
}

func preparedColumnMatches(actual gorm.ColumnType, requested Column) bool {
	definition := strings.TrimPrefix(requested.DDL, fmt.Sprintf("%q ", requested.Name))
	expected := strings.Fields(definition)[0]
	kind := strings.SplitN(expected, "(", 2)[0]
	if strings.HasSuffix(expected, "[]") {
		actualType := actual.DatabaseTypeName()
		switch kind {
		case "varchar":
			return actualType == "_varchar" || actualType == expected || actualType == strings.Replace(expected, "varchar", "character varying", 1)
		case "bigint[]":
			return actualType == "_int8" || actualType == expected
		}
	}
	switch kind {
	case "bigint":
		return actual.DatabaseTypeName() == "int8"
	case "boolean":
		return actual.DatabaseTypeName() == "bool"
	case "numeric":
		var precision, scale int64
		if _, err := fmt.Sscanf(expected, "numeric(%d,%d)", &precision, &scale); err != nil {
			return false
		}
		p, s, ok := actual.DecimalSize()
		return actual.DatabaseTypeName() == "numeric" && ok && p == precision && s == scale
	case "varchar":
		var length int64
		if _, err := fmt.Sscanf(expected, "varchar(%d)", &length); err != nil {
			return false
		}
		n, ok := actual.Length()
		return actual.DatabaseTypeName() == "varchar" && ok && n == length
	default:
		return actual.DatabaseTypeName() == kind
	}
}
