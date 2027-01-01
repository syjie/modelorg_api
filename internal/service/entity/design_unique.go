package entity

import (
	"regexp"
	"strings"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func designUniqueInput(rule model.EntityUniqueRule) UniqueRuleInput {
	id := rule.ID
	if id < 0 {
		id = 0
	}
	return UniqueRuleInput{ID: id, RuleKey: rule.RuleKey, Name: rule.Name, Fields: rule.FieldsJSON, IgnoreEmpty: rule.IgnoreEmpty,
		IgnoreCase: rule.IgnoreCase, IncludeDeleted: rule.IncludeDeleted, Enabled: rule.Enabled}
}

func sameUniqueDefinition(left, right model.EntityUniqueRule) bool {
	a, b := designUniqueInput(left), designUniqueInput(right)
	a.ID, b.ID = 0, 0
	return sameJSONValue(a, b)
}

func prepareDesignUniqueRules(tx *gorm.DB, live, next *DesignSnapshot, plan *DesignPlan, initial bool) error {
	existing := make(map[string]model.EntityUniqueRule)
	for _, rule := range live.UniqueRules {
		existing[rule.RuleKey] = rule
	}
	fields := fieldIndex(live.Fields)
	seen := make(map[string]bool)
	for _, rule := range next.UniqueRules {
		input, err := normalizeUniqueRuleInput(designUniqueInput(rule))
		if err != nil || seen[rule.RuleKey] || rule.EntityID != next.Entity.ID {
			plan.add("constraint", firstString(rule.FieldsJSON), "唯一规则标识、归属或配置无效", true)
			continue
		}
		seen[rule.RuleKey] = true
		items, err := uniqueRuleFields(next.Fields, input.Fields)
		if err != nil {
			plan.add("constraint", firstString(rule.FieldsJSON), err.Error(), true)
			continue
		}
		old, exists := existing[rule.RuleKey]
		if rule.ID > 0 && (!exists || old.ID != rule.ID) {
			plan.add("constraint", firstString(rule.FieldsJSON), "唯一规则身份无效", true)
			continue
		}
		changed := !exists || !sameUniqueDefinition(old, rule)
		if !initial && !changed {
			continue
		}
		if !initial && exists && old.Enabled {
			plan.add("constraint", firstString(rule.FieldsJSON), "线上唯一约束需要维护窗口和单独的结构迁移", true)
			continue
		}
		if !rule.Enabled {
			if changed {
				plan.add("constraint", firstString(rule.FieldsJSON), "保存停用的唯一规则", false)
			}
			continue
		}
		if !initial {
			safe := false
			for _, item := range items {
				if _, existed := fields[item.field.Field]; !existed && item.field.Type != "switch" && input.IgnoreEmpty {
					safe = true
				}
			}
			if !safe {
				plan.add("constraint", firstString(rule.FieldsJSON), "已有业务列新增唯一约束需要维护窗口", true)
				continue
			}
		}
		statement := uniqueIndexSQL(next.Entity, input, items)
		ready, found, err := preparedUniqueIndex(tx, next.Entity, input, statement)
		if err != nil {
			return err
		}
		if !ready {
			if !found {
				plan.DDL = append(plan.DDL, statement)
			}
			plan.add("structure", firstString(rule.FieldsJSON), "等待结构准备：唯一索引 "+uniqueRuleIndexName(next.Entity.ID, rule.RuleKey), true)
		} else if changed {
			plan.add("constraint", firstString(rule.FieldsJSON), "唯一约束已完成结构准备", false)
		}
	}
	for _, old := range live.UniqueRules {
		if seen[old.RuleKey] {
			continue
		}
		if old.Enabled {
			plan.add("constraint", firstString(old.FieldsJSON), "已存在的唯一约束需要先单独处理数据库索引", true)
		} else {
			plan.add("constraint", firstString(old.FieldsJSON), "删除停用的唯一规则", false)
		}
	}
	return nil
}

func preparedUniqueIndex(tx *gorm.DB, e *model.Entity, input UniqueRuleInput, expected string) (bool, bool, error) {
	var index struct {
		Definition string
		Valid      bool
		IsUnique   bool
		Ready      bool
	}
	result := tx.Table("pg_index AS i").
		Select("pg_get_indexdef(i.indexrelid) AS definition, i.indisvalid AS valid, i.indisunique AS is_unique, i.indisready AS ready").
		Joins("JOIN pg_class AS idx ON idx.oid = i.indexrelid").
		Joins("JOIN pg_class AS tbl ON tbl.oid = i.indrelid").
		Joins("JOIN pg_namespace AS ns ON ns.oid = tbl.relnamespace").
		Where("ns.nspname = current_schema() AND tbl.relname = ? AND idx.relname = ?", EntityTableName(e.APIName), uniqueRuleIndexName(e.ID, input.RuleKey)).
		Scan(&index)
	if result.Error != nil {
		return false, false, result.Error
	}
	if result.RowsAffected == 0 {
		return false, false, nil
	}
	ready := index.Valid && index.IsUnique && index.Ready &&
		normalizeUniqueIndexBody(index.Definition) == normalizeUniqueIndexBody(expected)
	return ready, true, nil
}

// PostgreSQL expands implicit casts and parentheses when showing an index
// definition. Normalize these syntactic changes while retaining each column,
// function, expression order and predicate.
var indexCast = regexp.MustCompile(`::(?:character varying|timestamp with time zone|timestamp without time zone|time without time zone|text|bigint|integer|smallint|numeric|boolean|date|varchar)(?:\([0-9,]+\))?`)

func normalizeUniqueIndexBody(sql string) string {
	sql = strings.ToLower(sql)
	var body string
	if index := strings.Index(sql, " using btree "); index >= 0 {
		body = sql[index+len(" using btree "):]
	} else if index := strings.Index(sql, " on "); index >= 0 {
		after := sql[index+4:]
		if start := strings.IndexByte(after, '('); start >= 0 {
			body = after[start:]
		}
	}
	body = indexCast.ReplaceAllString(body, "")
	return strings.NewReplacer(" ", "", "\n", "", "\t", "", "\r", "", "(", "", ")", "", "\"", "").Replace(body)
}

func applyPreparedUniqueRules(tx *gorm.DB, uid int64, live, next *DesignSnapshot) error {
	existing := make(map[string]model.EntityUniqueRule, len(live.UniqueRules))
	for _, rule := range live.UniqueRules {
		existing[rule.RuleKey] = rule
	}
	for _, rule := range next.UniqueRules {
		old, exists := existing[rule.RuleKey]
		delete(existing, rule.RuleKey)
		if exists && sameUniqueDefinition(old, rule) {
			continue
		}
		input := designUniqueInput(rule)
		if exists {
			input.ID = old.ID
		}
		if _, err := SaveUniqueRule(tx, uid, next.Entity.ID, input); err != nil {
			return err
		}
	}
	for _, rule := range existing {
		if err := DeleteUniqueRule(tx, uid, next.Entity.ID, rule.ID); err != nil {
			return err
		}
	}
	return nil
}
