package entity

import (
	"fmt"
	"math/big"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"

	"gorm.io/gorm"
)

// 每次试填每个关系只读取一次身份变量和规则，所有行共用同一时间。
type detailSampleContext struct {
	hasLookup bool
	now       time.Time
	variables map[string]any
	rules     []rules.Rule
}

// SampleAggregate 只返回经过权限和列校验的本次试填合计。
func (detail *EntityDetail) SampleAggregate(field string) (any, bool) {
	value, ok := detail.sampleAggregates[field]
	return value, ok
}

// WithDetailSamples 在独立的实体副本中保存本次试填的合计，不分配序号或写入明细。
func WithDetailSamples(db *gorm.DB, parent *EntityDetail, policy RuntimeFieldPolicy, changes []MasterDetailChange,
	uid, deptID int64, super bool, actor int64, actorSuper bool, now time.Time, guard LookupReadGuard) (*EntityDetail, error) {
	if err := validateMasterDetailWriteRequest("simulation", changes); err != nil {
		return nil, fmt.Errorf("%w：%v", ErrValidateFailed, err)
	}
	pending := map[int64][]MasterDetailRow{}
	for _, change := range changes {
		pending[change.RelationID] = change.Rows
	}
	copyDetail := *parent
	copyDetail.sampleAggregates = map[string]any{}
	for _, field := range parent.Fields {
		if field.Type != "masterDetail" || field.Status != model.FieldStatusEnabled {
			continue
		}
		relation, err := masterDetailRelationForField(db, parent, field.ID)
		if err != nil {
			return nil, err
		}
		if relation == nil {
			continue
		}
		rows := pending[relation.ID]
		delete(pending, relation.ID)
		config, err := MasterDetailSubtableConfigOf(*relation)
		if err != nil {
			return nil, err
		}
		if len(rows) < config.MinRows || config.MaxRows > 0 && len(rows) > config.MaxRows {
			return nil, fmt.Errorf("%w：%s 明细行数不符合限制", ErrValidateFailed, field.Label)
		}
		if len(rows) == 0 {
			continue
		}
		if !policy.CanWrite(field.Field) || !config.AllowAdd {
			return nil, ErrNoPermission
		}
		child, err := GetEntity(db, relation.TargetEntityID)
		if err != nil {
			return nil, err
		}
		if err := rejectDraftData(child.Entity); err != nil {
			return nil, err
		}
		var policies []RuntimeFieldPolicy
		var writers []RuntimeFieldPolicy
		createPolicy := RuntimeFieldPolicy{}
		for _, person := range []struct {
			id    int64
			super bool
		}{{uid, super}, {actor, actorSuper}} {
			if person.id <= 0 || person.super {
				continue
			}
			for _, op := range []string{"can_create", "can_view"} {
				var p RuntimeFieldPolicy
				var err error
				if override := designOverride(db, child.Entity.ID); override != nil {
					var allowed bool
					p, allowed, err = draftSnapshotPolicy(db, override, RelationPreviewPrincipal{UID: person.id}, op)
					if err == nil && !allowed {
						return nil, ErrNoPermission
					}
				} else {
					if err := CanAccessEntity(db, child.Entity, person.id, false, op); err != nil {
						return nil, err
					}
					p, err = LoadRuntimeFieldPolicyForOperation(db, child.Entity, child.Fields, person.id, false, op)
				}
				if err != nil {
					return nil, err
				}
				policies = append(policies, p)
				if op == "can_create" {
					writers = append(writers, p)
					if person.id == uid && !super {
						createPolicy = p
					}
				}
			}
		}
		variables, err := RuleVariablesAt(db, uid, deptID, now)
		if err != nil {
			return nil, err
		}
		ruleList := child.Rules
		if designOverride(db, child.Entity.ID) == nil {
			ruleList, err = loadEntityRules(db, child.Entity.ID)
			if err != nil {
				return nil, err
			}
		}
		child.sampleContext = &detailSampleContext{now: now, variables: variables, rules: ruleList}
		for _, relation := range child.Relations {
			if relation.Type == "lookup" {
				child.sampleContext.hasLookup = true
				break
			}
		}
		fields := fieldIndex(child.Fields)
		values := make([]map[string]any, 0, len(rows))
		for index, row := range rows {
			if row.Operation != "create" || row.ID != 0 || row.UpdateTime != nil || row.SortNo != nil && !config.AllowSort {
				return nil, fmt.Errorf("%w：%s 第 %d 行只能新增且须符合排序权限", ErrValidateFailed, field.Label, index+1)
			}
			if err := validateMasterDetailWritableColumns(config, row.Fields); err != nil {
				return nil, err
			}
			for key := range row.Fields {
				f, exists := fields[key]
				if !exists || f.Status != model.FieldStatusEnabled || f.IsSystem || f.Type == "serial" || f.Type == "masterDetail" {
					return nil, ErrNoPermission
				}
				for _, p := range writers {
					if !p.CanWrite(key) {
						return nil, ErrNoPermission
					}
				}
				for _, p := range policies {
					if !p.CanRead(key) {
						return nil, ErrNoPermission
					}
				}
			}
			if err := rejectComputedFieldPatch(child.Fields, row.Fields); err != nil {
				return nil, err
			}
			prepared := prepareCreateValues(child.Fields, row.Fields, uid, deptID, now)
			data, err := EvaluateEntityValuesWithLookupGuard(db, child, createPolicy, prepared, uid, deptID, super, nil, guard)
			if err != nil {
				return nil, fmt.Errorf("%s 第 %d 行：%w", field.Label, index+1, err)
			}
			if child.sampleContext.hasLookup {
				if err := validateLookupReferencesForRelations(db, child.Relations, child.Fields, uid, deptID, super, data); err != nil {
					return nil, err
				}
			}
			if err := validateOrganizationValues(db, child.Fields, data, nil, deptID); err != nil {
				return nil, err
			}
			for _, f := range child.Fields {
				if f.Status != model.FieldStatusEnabled || f.Type == "serial" || f.Type == "masterDetail" {
					continue
				}
				if err := validateNewChoices(&f, data[f.Field], nil); err != nil {
					return nil, fmt.Errorf("%s 第 %d 行：%w", field.Label, index+1, err)
				}
				if err := validateFieldValue(&f, data[f.Field]); err != nil {
					return nil, fmt.Errorf("%s 第 %d 行：%w", field.Label, index+1, err)
				}
			}
			values = append(values, data)
		}
		for _, target := range parent.Fields {
			if target.Status != model.FieldStatusEnabled {
				continue
			}
			agg, ok, err := FieldMasterDetailAggregate(target)
			if err != nil {
				return nil, err
			}
			if !ok || agg.RelationField != field.Field {
				continue
			}
			if agg.Function == "count" && agg.SourceField == "" {
				value, err := formatAggregateNumber(new(big.Rat).SetInt64(int64(len(values))), target)
				if err != nil {
					return nil, err
				}
				copyDetail.sampleAggregates[target.Field] = value
				continue
			}
			source, exists := fields[agg.SourceField]
			if !exists || source.Status != model.FieldStatusEnabled || masterDetailColumnPermission(config, source.Field) == MasterDetailColumnHidden {
				return nil, ErrNoPermission
			}
			for _, p := range policies {
				if !NewFieldVisibility(p, child.Fields).CanRead(source.Field) {
					return nil, ErrNoPermission
				}
			}
			value, err := aggregateDetailRows(values, source.Field, source, target, *agg)
			if err != nil {
				return nil, err
			}
			copyDetail.sampleAggregates[target.Field] = value
		}
	}
	if len(pending) > 0 {
		return nil, fmt.Errorf("%w：无效明细关系", ErrValidateFailed)
	}
	return &copyDetail, nil
}
