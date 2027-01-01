package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/design"
	"modelorg-api/internal/model"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var uniqueRuleKeyRE = regexp.MustCompile(`^[a-z][a-z0-9_]{1,30}$`)

// UniqueRuleInput 是创建或更新唯一规则的入参。
type UniqueRuleInput struct {
	ID             int64    `json:"id"`
	RuleKey        string   `json:"rule_key"`
	Name           string   `json:"name"`
	Fields         []string `json:"fields"`
	IgnoreEmpty    bool     `json:"ignore_empty"`
	IgnoreCase     bool     `json:"ignore_case"`
	IncludeDeleted bool     `json:"include_deleted"`
	Enabled        bool     `json:"enabled"`
}

// UniqueCheckResult 是唯一规则存量冲突检查结果。
type UniqueCheckResult struct {
	EntityID      int64            `json:"entity_id"`
	RuleKey       string           `json:"rule_key"`
	Fields        []string         `json:"fields"`
	ConflictCount int64            `json:"conflict_count"`
	RecordCount   int64            `json:"record_count"`
	Samples       []map[string]any `json:"samples"`
	Normalized    []string         `json:"normalized_fields"`
}

// ListUniqueRules 返回实体唯一规则。
func ListUniqueRules(db *gorm.DB, entityID int64) ([]model.EntityUniqueRule, error) {
	rulesList := make([]model.EntityUniqueRule, 0)
	err := db.Where("entity_id = ?", entityID).Order("id asc").Find(&rulesList).Error
	return rulesList, err
}

func normalizeUniqueRuleInput(input UniqueRuleInput) (UniqueRuleInput, error) {
	input.RuleKey = strings.TrimSpace(input.RuleKey)
	input.Name = strings.TrimSpace(input.Name)
	if !uniqueRuleKeyRE.MatchString(input.RuleKey) {
		return input, fmt.Errorf("%w：唯一规则标识需以小写字母开头，仅含小写字母/数字/下划线，2-31 位", ErrValidateFailed)
	}
	if input.Name == "" {
		return input, fmt.Errorf("%w：唯一规则名称不能为空", ErrValidateFailed)
	}
	seen := make(map[string]struct{}, len(input.Fields))
	fields := make([]string, 0, len(input.Fields))
	for _, field := range input.Fields {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		if _, exists := seen[field]; exists {
			return input, fmt.Errorf("%w：唯一规则字段 %s 重复", ErrValidateFailed, field)
		}
		seen[field] = struct{}{}
		fields = append(fields, field)
	}
	if len(fields) == 0 {
		return input, fmt.Errorf("%w：唯一规则至少需要一个字段", ErrValidateFailed)
	}
	input.Fields = fields
	return input, nil
}

type uniqueRuleField struct {
	field      model.EntityField
	column     string
	expression string
	emptySQL   string
	isText     bool
}

func uniqueRuleFields(fields []model.EntityField, names []string) ([]uniqueRuleField, error) {
	byName := fieldIndex(fields)
	result := make([]uniqueRuleField, 0, len(names))
	for _, name := range names {
		field, exists := byName[name]
		if !exists || field.Status != model.FieldStatusEnabled {
			return nil, fmt.Errorf("%w：唯一规则字段 %s 不存在或已停用", ErrValidateFailed, name)
		}
		if propsBool(field.PropsJSON, "multiple") {
			return nil, fmt.Errorf("%w：多值字段 %s 不能作为唯一约束", ErrValidateFailed, field.Label)
		}
		item := uniqueRuleField{field: field}
		switch field.Type {
		case "input", "textarea", "richtext", "select", "radio", "serial", "dataSource", "region":
			item.column = field.Field
			item.isText = true
			item.emptySQL = fmt.Sprintf(`"%s" IS NOT NULL AND "%s" <> ''`, item.column, item.column)
		case "lookup":
			item.column = field.Field + "_id"
			item.emptySQL = fmt.Sprintf(`"%s" IS NOT NULL AND "%s" <> 0`, item.column, item.column)
		case "member", "department":
			item.column = field.Field
			item.emptySQL = fmt.Sprintf(`"%s" IS NOT NULL AND "%s" <> 0`, item.column, item.column)
		case "number", "date", "datetime", "time", "switch":
			item.column = field.Field
			item.emptySQL = fmt.Sprintf(`"%s" IS NOT NULL`, item.column)
		default:
			return nil, fmt.Errorf("%w：字段 %s 的类型 %s 不支持唯一约束", ErrValidateFailed, field.Label, field.Type)
		}
		result = append(result, item)
	}
	return result, nil
}

func uniqueRuleIndexName(entityID int64, ruleKey string) string {
	return fmt.Sprintf("uk_ent_%d_%s", entityID, ruleKey)
}

func uniqueRuleExpressions(
	items []uniqueRuleField,
	ignoreCase, ignoreEmpty bool,
) []string {
	expressions := make([]string, 0, len(items)*2)
	for _, item := range items {
		if !ignoreEmpty {
			switch {
			case item.isText:
				expressions = append(expressions,
					fmt.Sprintf(`("%s" IS NULL OR "%s" = '')`, item.column, item.column),
				)
			case item.field.Type == "lookup" || item.field.Type == "member" ||
				item.field.Type == "department":
				expressions = append(expressions,
					fmt.Sprintf(`("%s" IS NULL OR "%s" = 0)`, item.column, item.column),
				)
			default:
				expressions = append(expressions, fmt.Sprintf(`("%s" IS NULL)`, item.column))
			}
		}
		valueExpression := fmt.Sprintf(`COALESCE("%s"::text, '')`, item.column)
		switch item.field.Type {
		case "date", "datetime":
			valueExpression = fmt.Sprintf(`COALESCE("%s", '2000-01-01')`, item.column)
		case "time":
			valueExpression = fmt.Sprintf(`COALESCE("%s", '00:00:00')`, item.column)
		}
		if ignoreCase && item.isText {
			valueExpression = "LOWER(" + valueExpression + ")"
		}
		expressions = append(expressions, valueExpression)
	}
	return expressions
}

func uniqueRulePredicate(items []uniqueRuleField, ignoreEmpty, includeDeleted bool) string {
	parts := make([]string, 0, len(items)+1)
	if !includeDeleted {
		parts = append(parts, `"is_deleted" = 0`)
	}
	if ignoreEmpty {
		for _, item := range items {
			parts = append(parts, item.emptySQL)
		}
	}
	if len(parts) == 0 {
		return "TRUE"
	}
	return strings.Join(parts, " AND ")
}

func uniqueIndexSQL(e *model.Entity, input UniqueRuleInput, items []uniqueRuleField) string {
	expressions := uniqueRuleExpressions(items, input.IgnoreCase, input.IgnoreEmpty)
	predicate := uniqueRulePredicate(items, input.IgnoreEmpty, input.IncludeDeleted)
	return fmt.Sprintf(
		`CREATE UNIQUE INDEX IF NOT EXISTS "%s" ON %s (%s) WHERE %s`,
		uniqueRuleIndexName(e.ID, input.RuleKey),
		EntityTableName(e.APIName),
		strings.Join(expressions, ", "),
		predicate,
	)
}

func uniqueRuleGroupedQuery(db *gorm.DB, e *model.Entity, input UniqueRuleInput, items []uniqueRuleField) *gorm.DB {
	expressions := uniqueRuleExpressions(items, input.IgnoreCase, input.IgnoreEmpty)
	predicate := uniqueRulePredicate(items, input.IgnoreEmpty, input.IncludeDeleted)
	query := db.Table(EntityTableName(e.APIName)).Where(predicate).Select("COUNT(*) AS cnt").Having("COUNT(*) > 1")
	if len(expressions) == 1 {
		return query.Group(expressions[0])
	}
	return query.Group(strings.Join(expressions, ", "))
}

// CheckUniqueRule 只读检查存量冲突数量与授权范围内样例。
func CheckUniqueRule(
	db *gorm.DB,
	e *model.Entity,
	fields []model.EntityField,
	input UniqueRuleInput,
	sampleLimit int,
) (*UniqueCheckResult, error) {
	normalized, err := normalizeUniqueRuleInput(input)
	if err != nil {
		return nil, err
	}
	items, err := uniqueRuleFields(fields, normalized.Fields)
	if err != nil {
		return nil, err
	}
	if e.Status == model.EntityStatusDraft {
		return &UniqueCheckResult{
			EntityID: e.ID, RuleKey: normalized.RuleKey, Fields: normalized.Fields,
			Samples: []map[string]any{}, Normalized: uniqueRuleExpressions(
				items, normalized.IgnoreCase, normalized.IgnoreEmpty,
			),
		}, nil
	}
	result := &UniqueCheckResult{
		EntityID: e.ID, RuleKey: normalized.RuleKey, Fields: normalized.Fields,
		Samples: []map[string]any{}, Normalized: uniqueRuleExpressions(
			items, normalized.IgnoreCase, normalized.IgnoreEmpty,
		),
	}
	sub := uniqueRuleGroupedQuery(db, e, normalized, items).Session(&gorm.Session{})
	var counts struct {
		ConflictCount int64
		RecordCount   int64
	}
	if err := db.Table("(?) AS dup", sub).Select(
		"COUNT(*) AS conflict_count, COALESCE(SUM(cnt), 0) AS record_count",
	).Scan(&counts).Error; err != nil {
		return nil, err
	}
	result.ConflictCount = counts.ConflictCount
	result.RecordCount = counts.RecordCount
	if counts.ConflictCount == 0 {
		return result, nil
	}
	if sampleLimit <= 0 || sampleLimit > 50 {
		sampleLimit = 5
	}
	expressions := uniqueRuleExpressions(
		items, normalized.IgnoreCase, normalized.IgnoreEmpty,
	)
	predicate := uniqueRulePredicate(items, normalized.IgnoreEmpty, normalized.IncludeDeleted)
	inner := db.Table(EntityTableName(e.APIName) + " AS t").
		Where(predicate).
		Select(fmt.Sprintf(
			"t.*, COUNT(*) OVER (PARTITION BY %s) AS __dup_count",
			strings.Join(expressions, ", "),
		))
	rows := make([]map[string]any, 0)
	if err := db.Table("(?) AS d", inner).
		Where("__dup_count > 1").
		Order("id asc").
		Limit(sampleLimit).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		sample := make(map[string]any, len(items)+2)
		if id, exists := row["id"]; exists {
			sample["id"] = id
		}
		if title, exists := row["title"]; exists {
			sample["title"] = title
		}
		for _, item := range items {
			sample[item.field.Field] = row[item.column]
		}
		result.Samples = append(result.Samples, sample)
	}
	return result, nil
}

// SaveUniqueRule 在事务内复检、落库并同步数据库唯一索引。
func SaveUniqueRule(db *gorm.DB, uid, entityID int64, input UniqueRuleInput) (*model.EntityUniqueRule, error) {
	normalized, err := normalizeUniqueRuleInput(input)
	if err != nil {
		return nil, err
	}
	var saved model.EntityUniqueRule
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := lockLiveDesignWrite(tx, entityID); err != nil {
			return err
		}
		var e model.Entity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&e, entityID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrEntityNotFound
			}
			return err
		}
		var fields []model.EntityField
		if err := tx.Where("entity_id = ?", entityID).Order("sort asc, id asc").Find(&fields).Error; err != nil {
			return err
		}
		items, err := uniqueRuleFields(fields, normalized.Fields)
		if err != nil {
			return err
		}
		if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext(?))`,
			fmt.Sprintf("entity_unique:%d", entityID)).Error; err != nil {
			return err
		}
		var existing model.EntityUniqueRule
		var existingFound bool
		if normalized.ID > 0 {
			if err := tx.First(&existing, normalized.ID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrUniqueRuleNotFound
				}
				return err
			}
			existingFound = true
		} else {
			findErr := tx.Where("entity_id = ? AND rule_key = ?", entityID, normalized.RuleKey).
				First(&existing).Error
			if findErr == nil {
				existingFound = true
				normalized.ID = existing.ID
			} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
				return findErr
			}
		}
		if existingFound && existing.EntityID != entityID {
			return ErrUniqueRuleNotFound
		}
		var duplicateKey model.EntityUniqueRule
		duplicateErr := tx.Where(
			"entity_id = ? AND rule_key = ? AND id <> ?",
			entityID, normalized.RuleKey, normalized.ID,
		).First(&duplicateKey).Error
		if duplicateErr == nil {
			return fmt.Errorf(
				"%w：唯一规则标识 %s 已存在", ErrUniqueConflict, normalized.RuleKey,
			)
		}
		if !errors.Is(duplicateErr, gorm.ErrRecordNotFound) {
			return duplicateErr
		}
		publishing, _ := tx.Statement.Context.Value(publishDesignKey{}).(int64)
		indexName := ""
		if normalized.Enabled {
			if e.Status == model.EntityStatusPublished {
				check, err := CheckUniqueRule(tx, &e, fields, normalized, 1)
				if err != nil {
					return err
				}
				if check.ConflictCount > 0 {
					return fmt.Errorf(
						"%w：规则 %s 存在 %d 组冲突（涉及 %d 条记录），请先修正数据",
						ErrUniqueConflict, normalized.Name, check.ConflictCount, check.RecordCount,
					)
				}
			}
			if publishing != entityID && existingFound && existing.IndexName != "" {
				if err := tx.Exec(fmt.Sprintf(`DROP INDEX IF EXISTS "%s"`, existing.IndexName)).Error; err != nil {
					return err
				}
			}
			if publishing != entityID && e.Status == model.EntityStatusPublished {
				if err := tx.Exec(uniqueIndexSQL(&e, normalized, items)).Error; err != nil {
					var pgErr *pgconn.PgError
					if errors.As(err, &pgErr) && pgErr.Code == "23505" {
						return fmt.Errorf("%w：%s（%s）已存在相同记录", ErrUniqueConflict, normalized.Name, strings.Join(normalized.Fields, "、"))
					}
					return err
				}
			}
			indexName = uniqueRuleIndexName(entityID, normalized.RuleKey)
		} else if publishing != entityID && existingFound && existing.IndexName != "" {
			if err := tx.Exec(fmt.Sprintf(`DROP INDEX IF EXISTS "%s"`, existing.IndexName)).Error; err != nil {
				return err
			}
		}
		fieldsJSON := normalized.Fields
		saved = model.EntityUniqueRule{
			ID: normalized.ID, EntityID: entityID, RuleKey: normalized.RuleKey, Name: normalized.Name,
			FieldsJSON: fieldsJSON, IgnoreEmpty: normalized.IgnoreEmpty, IgnoreCase: normalized.IgnoreCase,
			IncludeDeleted: normalized.IncludeDeleted, Enabled: normalized.Enabled, IndexName: indexName,
			UpdateUID: uid,
		}
		if existingFound {
			saved.CreateUID = existing.CreateUID
			saved.CreateTime = existing.CreateTime
			if err := tx.Model(&model.EntityUniqueRule{}).Where("id = ?", existing.ID).
				Select("RuleKey", "Name", "FieldsJSON", "IgnoreEmpty", "IgnoreCase", "IncludeDeleted",
					"Enabled", "IndexName", "UpdateUID", "UpdateTime").Updates(&saved).Error; err != nil {
				return err
			}
		} else {
			saved.CreateUID = uid
			if err := tx.Create(&saved).Error; err != nil {
				return err
			}
		}
		var savedCheck model.EntityUniqueRule
		if err := tx.First(&savedCheck, saved.ID).Error; err != nil {
			return err
		}
		saved = savedCheck
		before := ""
		after, _ := json.Marshal(map[string]any{
			"rule_key": saved.RuleKey, "name": saved.Name, "fields": saved.FieldsJSON,
			"ignore_empty": saved.IgnoreEmpty, "ignore_case": saved.IgnoreCase,
			"include_deleted": saved.IncludeDeleted, "enabled": saved.Enabled,
			"index_name": saved.IndexName,
		})
		if existingFound {
			beforeData, _ := json.Marshal(map[string]any{
				"rule_key": existing.RuleKey, "name": existing.Name, "fields": existing.FieldsJSON,
				"ignore_empty": existing.IgnoreEmpty, "ignore_case": existing.IgnoreCase,
				"include_deleted": existing.IncludeDeleted, "enabled": existing.Enabled,
				"index_name": existing.IndexName,
			})
			before = string(beforeData)
		}
		event := model.LogEventUpdate
		if !existingFound {
			event = model.LogEventAdd
		}
		return audit.Record(
			tx, model.EntityUniqueRule{}.TableName(), saved.ID,
			event, "unique_rule", before, string(after), uid,
		)
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

// DeleteUniqueRule 删除唯一规则并移除其数据库唯一索引。
func DeleteUniqueRule(db *gorm.DB, uid, entityID, ruleID int64) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := lockLiveDesignWrite(tx, entityID); err != nil {
			return err
		}
		if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext(?))`,
			fmt.Sprintf("entity_unique:%d", entityID)).Error; err != nil {
			return err
		}
		var rule model.EntityUniqueRule
		if err := tx.Where("id = ? AND entity_id = ?", ruleID, entityID).First(&rule).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUniqueRuleNotFound
			}
			return err
		}
		publishing, _ := tx.Statement.Context.Value(publishDesignKey{}).(int64)
		if publishing != entityID && rule.IndexName != "" {
			if err := tx.Exec(fmt.Sprintf(`DROP INDEX IF EXISTS "%s"`, rule.IndexName)).Error; err != nil {
				return err
			}
		}
		if err := tx.Delete(&model.EntityUniqueRule{}, rule.ID).Error; err != nil {
			return err
		}
		return audit.Record(
			tx, model.EntityUniqueRule{}.TableName(), rule.ID,
			model.LogEventDelete, "unique_rule", rule.RuleKey, "", uid,
		)
	})
}

// ValidateUniqueRuleSet 检查唯一规则字段、类型与重复标识。
func ValidateUniqueRuleSet(db *gorm.DB, detail *EntityDetail) ([]design.Issue, error) {
	var rulesList []model.EntityUniqueRule
	if err := db.Where("entity_id = ?", detail.Entity.ID).Order("id asc").Find(&rulesList).Error; err != nil {
		return nil, err
	}
	issues := make([]design.Issue, 0)
	seenKeys := make(map[string]struct{}, len(rulesList))
	for _, rule := range rulesList {
		input := UniqueRuleInput{
			ID: rule.ID, RuleKey: rule.RuleKey, Name: rule.Name, Fields: rule.FieldsJSON,
			IgnoreEmpty: rule.IgnoreEmpty, IgnoreCase: rule.IgnoreCase,
			IncludeDeleted: rule.IncludeDeleted, Enabled: rule.Enabled,
		}
		normalized, err := normalizeUniqueRuleInput(input)
		if err == nil {
			_, err = uniqueRuleFields(detail.Fields, normalized.Fields)
		}
		if err != nil {
			issues = append(issues, design.Issue{
				Rule: "unique_rule.invalid", Severity: design.SeverityError, Step: "fields",
				EntityID: detail.Entity.ID, Field: firstString(rule.FieldsJSON),
				Path: fmt.Sprintf("unique_rules.%d", rule.ID), Message: err.Error(),
			})
		}
		if _, duplicate := seenKeys[rule.RuleKey]; duplicate {
			issues = append(issues, design.Issue{
				Rule: "unique_rule.duplicate_key", Severity: design.SeverityError, Step: "fields",
				EntityID: detail.Entity.ID, Path: fmt.Sprintf("unique_rules.%d.rule_key", rule.ID),
				Message: fmt.Sprintf("唯一规则标识 %s 重复", rule.RuleKey),
			})
		}
		seenKeys[rule.RuleKey] = struct{}{}
	}
	return issues, nil
}

func firstString(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// buildEnabledUniqueIndexSQL 为发布实体补齐已启用唯一规则索引。
func buildEnabledUniqueIndexSQL(db *gorm.DB, e *model.Entity, fields []model.EntityField) ([]string, error) {
	var rulesList []model.EntityUniqueRule
	if err := db.Where("entity_id = ? AND enabled = true", e.ID).Order("id asc").Find(&rulesList).Error; err != nil {
		return nil, err
	}
	stmts := make([]string, 0, len(rulesList))
	for _, rule := range rulesList {
		input := UniqueRuleInput{
			RuleKey: rule.RuleKey, Name: rule.Name, Fields: rule.FieldsJSON,
			IgnoreEmpty: rule.IgnoreEmpty, IgnoreCase: rule.IgnoreCase,
			IncludeDeleted: rule.IncludeDeleted, Enabled: true,
		}
		items, err := uniqueRuleFields(fields, rule.FieldsJSON)
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, uniqueIndexSQL(e, input, items))
	}
	return stmts, nil
}

func uniqueRuleReferencedByField(db *gorm.DB, entityID int64, field string) (string, error) {
	rulesList, err := ListUniqueRules(db, entityID)
	if err != nil {
		return "", err
	}
	for _, rule := range rulesList {
		for _, used := range rule.FieldsJSON {
			if used == field && rule.Enabled {
				return rule.Name, nil
			}
		}
	}
	return "", nil
}

func mapUniqueRuleViolation(db *gorm.DB, e *model.Entity, err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return err
	}
	var rule model.EntityUniqueRule
	if findErr := db.Where("entity_id = ? AND index_name = ?", e.ID, pgErr.ConstraintName).
		First(&rule).Error; findErr != nil {
		conflict := uniqueConstraintConflict(pgErr.ConstraintName)
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			return conflict
		}
		return errors.Join(conflict, findErr)
	}
	var fields []model.EntityField
	if fieldsErr := db.Where("entity_id = ?", e.ID).Find(&fields).Error; fieldsErr != nil {
		conflict := fmt.Errorf(
			"%w：%s（%s）已存在相同记录",
			ErrUniqueConflict, rule.Name, strings.Join(rule.FieldsJSON, "、"),
		)
		return errors.Join(conflict, fieldsErr)
	}
	byName := fieldIndex(fields)
	labels := make([]string, 0, len(rule.FieldsJSON))
	for _, name := range rule.FieldsJSON {
		if field, exists := byName[name]; exists {
			labels = append(labels, field.Label)
		} else {
			labels = append(labels, name)
		}
	}
	sort.Strings(labels)
	return fmt.Errorf(
		"%w：%s（%s）已存在相同记录",
		ErrUniqueConflict, rule.Name, strings.Join(labels, "、"),
	)
}

func uniqueConstraintConflict(constraintName string) error {
	constraintName = strings.TrimSpace(constraintName)
	if constraintName == "" {
		return fmt.Errorf("%w：存在相同记录", ErrUniqueConflict)
	}
	return fmt.Errorf("%w：%s 存在相同记录", ErrUniqueConflict, constraintName)
}
