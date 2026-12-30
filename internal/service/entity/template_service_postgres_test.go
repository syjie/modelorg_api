package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"

	"gorm.io/gorm"
)

func TestEntityTemplateSavePreviewInstantiateAndCopyAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback entity template test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		uid := int64(1)
		target, err := CreateEntity(tx, uid, CreateInput{
			Name:    "模板目标实体",
			APIName: fmt.Sprintf("template_target_%d", suffix),
		})
		if err != nil {
			return err
		}
		if _, err := AddField(tx, nil, uid, target.ID, FieldInput{
			Field: "code", Type: "input", Label: "编码", Sort: 1,
		}); err != nil {
			return err
		}
		source, err := CreateEntity(tx, uid, CreateInput{
			Name:    "模板源实体",
			APIName: fmt.Sprintf("template_source_%d", suffix),
		})
		if err != nil {
			return err
		}
		stateField, err := AddField(tx, nil, uid, source.ID, FieldInput{
			Field: "state", Type: "select", Label: "状态", Sort: 1,
			OptionsJSON: []map[string]any{
				{"label": "打开", "value": "open"},
				{"label": "关闭", "value": "closed"},
			},
		})
		if err != nil {
			return err
		}
		noteField, err := AddField(tx, nil, uid, source.ID, FieldInput{
			Field: "note", Type: "input", Label: "说明", Sort: 5,
		})
		if err != nil {
			return err
		}
		lookupField, err := AddField(tx, nil, uid, source.ID, FieldInput{
			Field: "owner_ref", Type: "lookup", Label: "目标", Sort: 3,
			Relation: &RelationInput{
				TargetEntityID:    target.ID,
				RelationName:      "目标",
				TitleField:        "title",
				DisplayFieldsJSON: []string{"code"},
				WritebackJSON: map[string]any{
					"note": map[string]any{"source_field": "code"},
				},
			},
		})
		if err != nil {
			return err
		}
		if _, err := SaveLayout(tx, uid, source.ID, "list", SaveLayoutInput{
			Name: "模板列表布局",
			SchemaJSON: map[string]any{
				"fields": []map[string]any{
					{"field": "title", "visible": true, "width": "full"},
					{"field": "state", "visible": true, "width": "half"},
					{"field": "note", "visible": true, "width": "half"},
				},
			},
		}); err != nil {
			return err
		}
		sourceRule := rules.Rule{
			ID: "note_required_when_open", Name: "打开时说明必填", Enabled: true,
			Priority: 10, Trigger: rules.TriggerSubmit,
			When: rules.Condition{
				Field: "state", Op: "eq", Value: "open",
			},
			Then: []rules.Action{{
				Target: "note", Action: rules.ActionRequired, Value: true,
			}},
		}
		if _, err := SaveEntityRules(tx, uid, source.ID, SaveEntityRulesInput{
			ExpectedRevision: 0, Rules: []rules.Rule{sourceRule},
		}); err != nil {
			return err
		}
		uniqueRule, err := SaveUniqueRule(tx, uid, source.ID, UniqueRuleInput{
			RuleKey: "state_note", Name: "状态与说明唯一", Fields: []string{"state", "note"},
			Enabled: false,
		})
		if err != nil {
			return err
		}
		role := &model.Role{
			Name: "模板授权角色", Code: fmt.Sprintf("template_role_%d", suffix), Status: 1,
		}
		if err := tx.Create(role).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityAcl{
			EntityID: source.ID, RoleID: role.ID, CanView: true, CanEdit: true,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityFieldAcl{
			EntityID: source.ID, RoleID: role.ID,
			FieldID: stateField.ID, Access: FieldAccessEdit,
		}).Error; err != nil {
			return err
		}
		sourceView, err := CreateEntityView(tx, source.ID, uid, true, true, EntityViewInput{
			Name: "打开记录", Scope: ViewScopeShared, ViewType: ViewTypeList,
			Config: EntityViewConfig{
				Fields: []string{"title", "state", "note"},
				FilterGroups: []EntityViewFilterGroup{{
					Logic: "and",
					Filters: []EntityViewFilter{{
						Field: "state", Operator: "eq", Value: "open",
					}},
				}},
			},
			RoleIDs: []int64{role.ID},
		})
		if err != nil {
			return err
		}
		sourceRules, err := loadEntityRules(tx, source.ID)
		if err != nil || len(sourceRules) != 1 {
			return fmt.Errorf("source rules = %+v, err = %v", sourceRules, err)
		}
		detail, err := GetEntity(tx, source.ID)
		if err != nil {
			return err
		}
		var layoutID int64
		for _, layout := range detail.Layouts {
			if layout.LayoutType == "list" {
				layoutID = layout.ID
				break
			}
		}
		var relationIDs []int64
		for _, relation := range detail.Relations {
			relationIDs = append(relationIDs, relation.ID)
		}
		selection := EntityTemplateSelection{
			FieldIDs: []int64{stateField.ID, noteField.ID, lookupField.ID},
			Options: []EntityTemplateOptionSelection{{
				FieldID: stateField.ID, Values: []string{"open"},
			}},
			RelationIDs:   relationIDs,
			LayoutIDs:     []int64{layoutID},
			RuleKeys:      []string{sourceRule.ID},
			UniqueRuleIDs: []int64{uniqueRule.ID},
			ViewIDs:       []int64{sourceView.ID},
		}
		saved, err := SaveEntityTemplate(tx, uid, source.ID, EntityTemplateSaveInput{
			Name:        fmt.Sprintf("模板-%d", suffix),
			Description: "跨实体关系需重新绑定",
			Selection:   selection,
		})
		if err != nil {
			return err
		}
		if saved.Counts.Fields != 3 || saved.Counts.Relations != 1 ||
			saved.Counts.Layouts != 1 || saved.Counts.Rules != 1 ||
			saved.Counts.UniqueRules != 1 || saved.Counts.Views != 1 {
			return fmt.Errorf("template counts = %+v", saved.Counts)
		}
		if len(saved.Definition.Fields) != 3 ||
			len(saved.Definition.Fields[0].OptionsJSON) != 1 ||
			saved.Definition.Fields[0].OptionsJSON[0]["value"] != "open" {
			return fmt.Errorf("template field options = %+v", saved.Definition.Fields)
		}
		if saved.Definition.Relations[0].TargetAPIName != target.APIName {
			return fmt.Errorf("template relation target = %+v", saved.Definition.Relations[0])
		}
		if saved.Definition.Views[0].Config.Fields == nil {
			return fmt.Errorf("template view config missing")
		}
		definitionJSON, err := json.Marshal(saved.Definition)
		if err != nil {
			return err
		}
		for _, forbidden := range []string{`"role_ids"`, `"create_uid"`, `"update_uid"`} {
			if strings.Contains(string(definitionJSON), forbidden) {
				return fmt.Errorf("template definition leaked %s: %s", forbidden, definitionJSON)
			}
		}

		api1 := fmt.Sprintf("template_first_%d", suffix)
		unmapped, err := PreviewEntityTemplateInstantiation(tx, saved.ID, EntityTemplateInstantiateInput{
			Name: "模板实例一", APIName: api1,
		})
		if err != nil {
			return err
		}
		if unmapped.Valid || !templateHasIssue(unmapped.Issues, "relation.target_unmapped") {
			return fmt.Errorf("unmapped preview = %+v", unmapped)
		}
		if _, err := InstantiateEntityTemplate(tx, uid, saved.ID, EntityTemplateInstantiateInput{
			Name: "未绑定实例", APIName: fmt.Sprintf("template_unmapped_%d", suffix),
		}); !errors.Is(err, ErrTemplateInstantiateInvalid) {
			return fmt.Errorf("direct unmapped instantiate error = %v", err)
		}
		mappedInput := EntityTemplateInstantiateInput{
			Name: "模板实例一", APIName: api1,
			RelationTargets: map[string]string{target.APIName: target.APIName},
		}
		preview, err := PreviewEntityTemplateInstantiation(tx, saved.ID, mappedInput)
		if err != nil {
			return err
		}
		if !preview.Valid || len(preview.RelationTargets) != 1 ||
			preview.RelationTargets[0].MappedName != target.Name {
			return fmt.Errorf("mapped preview = %+v", preview)
		}
		targetWithoutCode, err := CreateEntity(tx, uid, CreateInput{
			Name:    "缺少依赖字段的目标",
			APIName: fmt.Sprintf("template_target_without_code_%d", suffix),
		})
		if err != nil {
			return err
		}
		missingTargetField, err := PreviewEntityTemplateInstantiation(tx, saved.ID, EntityTemplateInstantiateInput{
			Name: "目标字段缺失", APIName: fmt.Sprintf("template_missing_target_field_%d", suffix),
			RelationTargets: map[string]string{target.APIName: targetWithoutCode.APIName},
		})
		if err != nil {
			return err
		}
		if missingTargetField.Valid ||
			!templateHasIssue(missingTargetField.Issues, "relation.target_field_missing") {
			return fmt.Errorf("missing target field preview = %+v", missingTargetField)
		}
		first, err := InstantiateEntityTemplate(tx, uid, saved.ID, mappedInput)
		if err != nil {
			return err
		}
		if first.Status != model.EntityStatusDraft ||
			first.FieldCount != 3 || first.ViewCount != 1 || first.RuleCount != 1 ||
			first.UniqueRuleCount != 1 || first.RelationCount != 1 ||
			first.LayoutCount != 1 {
			return fmt.Errorf("first instantiated entity = %+v", first)
		}
		firstDetail, err := GetEntity(tx, first.EntityID)
		if err != nil {
			return err
		}
		var instantiatedNoteID, instantiatedLookupID int64
		for _, field := range firstDetail.Fields {
			if field.Field == "state" {
				if field.ID == stateField.ID || len(field.OptionsJSON) != 1 ||
					field.OptionsJSON[0]["value"] != "open" {
					return fmt.Errorf("instantiated select field = %+v", field)
				}
			}
			if field.Field == "note" {
				instantiatedNoteID = field.ID
			}
			if field.Field == "owner_ref" && field.ID == lookupField.ID {
				return fmt.Errorf("instantiated field reused source id: %+v", field)
			}
			if field.Field == "owner_ref" {
				instantiatedLookupID = field.ID
			}
		}
		if instantiatedNoteID == 0 || instantiatedLookupID == 0 ||
			instantiatedNoteID >= instantiatedLookupID {
			return fmt.Errorf(
				"writeback dependency creation order: note=%d lookup=%d",
				instantiatedNoteID, instantiatedLookupID,
			)
		}
		for _, relation := range firstDetail.Relations {
			if relation.FieldID == lookupField.ID || relation.TargetEntityID != target.ID {
				return fmt.Errorf("instantiated relation = %+v", relation)
			}
		}
		var grants int64
		if err := tx.Model(&model.EntityViewGrant{}).
			Joins("JOIN ya_entity_view ON ya_entity_view.id = ya_entity_view_grant.view_id").
			Where("ya_entity_view.entity_id = ?", first.EntityID).
			Count(&grants).Error; err != nil {
			return err
		}
		if grants != 0 {
			return fmt.Errorf("instantiated view inherited grants = %d", grants)
		}
		api2 := fmt.Sprintf("template_second_%d", suffix)
		second, err := InstantiateEntityTemplate(tx, uid, saved.ID, EntityTemplateInstantiateInput{
			Name: "模板实例二", APIName: api2,
			RelationTargets: map[string]string{target.APIName: target.APIName},
		})
		if err != nil {
			return err
		}
		if first.EntityID == second.EntityID {
			return errors.New("two template instances reused entity id")
		}
		firstLayout, err := GetLayout(tx, first.EntityID, "list")
		if err != nil {
			return err
		}
		secondLayoutBefore, err := GetLayout(tx, second.EntityID, "list")
		if err != nil {
			return err
		}
		if _, err := SaveLayout(tx, uid, first.EntityID, "list", SaveLayoutInput{
			Name: "修改后的列表",
			SchemaJSON: map[string]any{
				"fields": []map[string]any{
					{"field": "title", "visible": true, "width": "full"},
				},
			},
		}); err != nil {
			return err
		}
		firstLayoutAfter, err := GetLayout(tx, first.EntityID, "list")
		if err != nil {
			return err
		}
		secondLayoutAfter, err := GetLayout(tx, second.EntityID, "list")
		if err != nil {
			return err
		}
		if firstLayoutAfter.Name != "修改后的列表" ||
			secondLayoutAfter.Name != secondLayoutBefore.Name ||
			len(secondLayoutAfter.SchemaJSON) == 0 ||
			len(secondLayoutBefore.SchemaJSON) == 0 {
			return fmt.Errorf(
				"template instances shared layout state: first=%+v second=%+v before=%+v",
				firstLayoutAfter, secondLayoutAfter, secondLayoutBefore,
			)
		}
		_ = firstLayout

		conflict, err := PreviewEntityTemplateInstantiation(tx, saved.ID, EntityTemplateInstantiateInput{
			Name: "冲突实体", APIName: source.APIName,
			RelationTargets: map[string]string{target.APIName: target.APIName},
		})
		if err != nil {
			return err
		}
		if conflict.Valid || !templateHasIssue(conflict.Issues, "entity.api_name_conflict") {
			return fmt.Errorf("api conflict preview = %+v", conflict)
		}

		copyAPI := fmt.Sprintf("template_copy_%d", suffix)
		if err := tx.Model(&model.Entity{}).
			Where("id = ?", source.ID).
			Update("status", model.EntityStatusPublished).Error; err != nil {
			return err
		}
		copyInput := EntityTemplateInstantiateInput{
			Name: "结构复制实体", APIName: copyAPI,
			RelationTargets: map[string]string{target.APIName: target.APIName},
		}
		copyPreview, err := PreviewEntityStructureCopy(tx, source.ID, copyInput)
		if err != nil {
			return err
		}
		if !copyPreview.Valid {
			return fmt.Errorf("structure copy preview = %+v", copyPreview)
		}
		copied, err := CopyEntityStructure(tx, uid, source.ID, copyInput)
		if err != nil {
			return err
		}
		if copied.Status != model.EntityStatusDraft ||
			copied.FieldCount != 3 || copied.RuleCount != 1 ||
			copied.UniqueRuleCount != 1 || copied.ViewCount != 1 ||
			copied.RelationCount != 1 || copied.LayoutCount != 3 {
			return fmt.Errorf("structure copy result = %+v", copied)
		}
		var aclCount int64
		if err := tx.Model(&model.EntityAcl{}).
			Where("entity_id = ?", copied.EntityID).Count(&aclCount).Error; err != nil {
			return err
		}
		if aclCount != 0 {
			return fmt.Errorf("structure copy inherited entity acl = %d", aclCount)
		}
		if err := tx.Model(&model.EntityViewGrant{}).
			Joins("JOIN ya_entity_view ON ya_entity_view.id = ya_entity_view_grant.view_id").
			Where("ya_entity_view.entity_id = ?", copied.EntityID).
			Count(&grants).Error; err != nil {
			return err
		}
		if grants != 0 {
			return fmt.Errorf("structure copy inherited view grants = %d", grants)
		}

		var templateLogs []model.SystemLog
		if err := tx.Where(
			"table_name = ? AND pk_id = ? AND event = ?",
			model.EntityTemplate{}.TableName(), saved.ID, model.LogEventAdd,
		).Find(&templateLogs).Error; err != nil {
			return err
		}
		auditedFields := make(map[string]bool, len(templateLogs))
		for _, item := range templateLogs {
			auditedFields[item.Field] = true
		}
		if len(templateLogs) != 3 ||
			!auditedFields["name"] ||
			!auditedFields["description"] ||
			!auditedFields["definition_json"] {
			return fmt.Errorf("template audit = %+v", templateLogs)
		}
		if err := DeleteEntityTemplate(tx, uid, saved.ID); err != nil {
			return err
		}
		if _, err := GetEntityTemplate(tx, saved.ID); !errors.Is(err, ErrTemplateNotFound) {
			return fmt.Errorf("deleted template error = %v", err)
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("entity template postgres test error = %v", err)
	}
}

func TestEntityTemplateFormulaAggregateAndMasterDetailDependenciesAgainstPostgres(
	t *testing.T,
) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback template dependency test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		uid := int64(1)
		child, err := CreateEntity(tx, uid, CreateInput{
			Name: "模板明细子实体", APIName: fmt.Sprintf("template_child_%d", suffix),
		})
		if err != nil {
			return err
		}
		if _, err := AddField(tx, nil, uid, child.ID, FieldInput{
			Field: "amount", Type: "number", Label: "金额", Sort: 1,
		}); err != nil {
			return err
		}
		source, err := CreateEntity(tx, uid, CreateInput{
			Name: "模板依赖源实体", APIName: fmt.Sprintf("template_dependency_%d", suffix),
		})
		if err != nil {
			return err
		}
		itemsField, err := AddField(tx, nil, uid, source.ID, FieldInput{
			Field: "items", Type: "masterDetail", Label: "明细", Sort: 20,
			Relation: &RelationInput{
				TargetEntityID: child.ID,
				RelationName:   "明细",
				TitleField:     "title",
				SubtableJSON: map[string]any{
					"columns": []map[string]any{
						{"field": "amount", "permission": "edit"},
					},
				},
			},
		})
		if err != nil {
			return err
		}
		totalField, err := AddField(tx, nil, uid, source.ID, FieldInput{
			Field: "total", Type: "number", Label: "合计", Sort: 1,
			PropsJSON: map[string]any{"aggregate": map[string]any{
				"relation_field": "items",
				"source_field":   "amount",
				"function":       "sum",
			}},
		})
		if err != nil {
			return err
		}
		asOfField, err := AddField(tx, nil, uid, source.ID, FieldInput{
			Field: "as_of", Type: "date", Label: "统计日期", Sort: 3,
			FormulaJSON: map[string]any{
				"expression":      "today",
				"result_type":     "date",
				"formula_version": 1,
			},
		})
		if err != nil {
			return err
		}
		detail, err := GetEntity(tx, source.ID)
		if err != nil {
			return err
		}
		var masterDetailRelationID int64
		for _, relation := range detail.Relations {
			if relation.FieldID == itemsField.ID {
				masterDetailRelationID = relation.ID
				break
			}
		}
		if masterDetailRelationID == 0 {
			return errors.New("source master-detail relation missing")
		}
		saved, err := SaveEntityTemplate(tx, uid, source.ID, EntityTemplateSaveInput{
			Name: fmt.Sprintf("模板依赖-%d", suffix),
			Selection: EntityTemplateSelection{
				FieldIDs:    []int64{itemsField.ID, totalField.ID, asOfField.ID},
				RelationIDs: []int64{masterDetailRelationID},
			},
		})
		if err != nil {
			return err
		}
		if saved.Counts.Fields != 3 || saved.Counts.Relations != 1 {
			return fmt.Errorf("dependency template counts = %+v", saved.Counts)
		}
		if _, err := SaveEntityTemplate(tx, uid, source.ID, EntityTemplateSaveInput{
			Name: fmt.Sprintf("模板缺少主从字段-%d", suffix),
			Selection: EntityTemplateSelection{
				FieldIDs: []int64{totalField.ID},
			},
		}); !errors.Is(err, ErrTemplateSelectionInvalid) {
			return fmt.Errorf("aggregate without relation error = %v", err)
		}

		conflict, err := PreviewEntityTemplateInstantiation(tx, saved.ID, EntityTemplateInstantiateInput{
			Name:    "主从重绑冲突",
			APIName: fmt.Sprintf("template_master_conflict_%d", suffix),
			RelationTargets: map[string]string{
				child.APIName: child.APIName,
			},
		})
		if err != nil {
			return err
		}
		if conflict.Valid ||
			!templateHasIssue(conflict.Issues, "relation.master_detail_target_conflict") {
			return fmt.Errorf("master-detail conflict preview = %+v", conflict)
		}

		missingAmount, err := CreateEntity(tx, uid, CreateInput{
			Name:    "无金额子实体",
			APIName: fmt.Sprintf("template_child_no_amount_%d", suffix),
		})
		if err != nil {
			return err
		}
		missingAggregate, err := PreviewEntityTemplateInstantiation(tx, saved.ID, EntityTemplateInstantiateInput{
			Name:    "聚合字段缺失",
			APIName: fmt.Sprintf("template_aggregate_missing_%d", suffix),
			RelationTargets: map[string]string{
				child.APIName: missingAmount.APIName,
			},
		})
		if err != nil {
			return err
		}
		if missingAggregate.Valid ||
			!templateHasIssue(
				missingAggregate.Issues,
				"field.aggregate_target_source_missing",
			) {
			return fmt.Errorf("aggregate target preview = %+v", missingAggregate)
		}
		if !templateHasIssue(
			missingAggregate.Issues,
			"relation.target_field_missing",
		) {
			return fmt.Errorf(
				"subtable column dependency preview = %+v",
				missingAggregate,
			)
		}

		nestedTarget, err := CreateEntity(tx, uid, CreateInput{
			Name:    "嵌套主从目标",
			APIName: fmt.Sprintf("template_child_nested_%d", suffix),
		})
		if err != nil {
			return err
		}
		leaf, err := CreateEntity(tx, uid, CreateInput{
			Name:    "嵌套叶子实体",
			APIName: fmt.Sprintf("template_child_leaf_%d", suffix),
		})
		if err != nil {
			return err
		}
		if _, err := AddField(tx, nil, uid, nestedTarget.ID, FieldInput{
			Field: "amount", Type: "masterDetail", Label: "嵌套明细", Sort: 1,
			Relation: &RelationInput{
				TargetEntityID: leaf.ID,
				RelationName:   "嵌套明细",
				TitleField:     "title",
			},
		}); err != nil {
			return err
		}
		nestedPreview, err := PreviewEntityTemplateInstantiation(
			tx, saved.ID, EntityTemplateInstantiateInput{
				Name:    "子表嵌套预览",
				APIName: fmt.Sprintf("template_nested_preview_%d", suffix),
				RelationTargets: map[string]string{
					child.APIName: nestedTarget.APIName,
				},
			},
		)
		if err != nil {
			return err
		}
		if nestedPreview.Valid ||
			!templateHasIssue(
				nestedPreview.Issues,
				"relation.subtable_column_nested",
			) || !templateHasIssue(nestedPreview.Issues, "relation.master_detail_target_nested") {
			return fmt.Errorf(
				"nested subtable column preview = %+v",
				nestedPreview,
			)
		}

		boundChild, err := CreateEntity(tx, uid, CreateInput{
			Name:    "可绑定明细子实体",
			APIName: fmt.Sprintf("template_child_bound_%d", suffix),
		})
		if err != nil {
			return err
		}
		if _, err := AddField(tx, nil, uid, boundChild.ID, FieldInput{
			Field: "amount", Type: "number", Label: "金额", Sort: 1,
		}); err != nil {
			return err
		}
		input := EntityTemplateInstantiateInput{
			Name:    "依赖模板实例",
			APIName: fmt.Sprintf("template_dependency_instance_%d", suffix),
			RelationTargets: map[string]string{
				child.APIName: boundChild.APIName,
			},
		}
		preview, err := PreviewEntityTemplateInstantiation(tx, saved.ID, input)
		if err != nil {
			return err
		}
		if !preview.Valid {
			return fmt.Errorf("dependency preview = %+v", preview)
		}
		instance, err := InstantiateEntityTemplate(tx, uid, saved.ID, input)
		if err != nil {
			return err
		}
		instanceDetail, err := GetEntity(tx, instance.EntityID)
		if err != nil {
			return err
		}
		createdFields := make(map[string]model.EntityField, len(instanceDetail.Fields))
		for _, field := range instanceDetail.Fields {
			createdFields[field.Field] = field
		}
		itemsAfter, itemsOK := createdFields["items"]
		totalAfter, totalOK := createdFields["total"]
		if !itemsOK || !totalOK || itemsAfter.ID >= totalAfter.ID {
			return fmt.Errorf(
				"aggregate dependency creation order: items=%+v total=%+v",
				itemsAfter, totalAfter,
			)
		}
		if createdFields["as_of"].Field == "" {
			return errors.New("formula system-variable field was not instantiated")
		}

		lookupChild, err := CreateEntity(tx, uid, CreateInput{
			Name:    "空标题字段目标",
			APIName: fmt.Sprintf("template_lookup_child_%d", suffix),
		})
		if err != nil {
			return err
		}
		refField, err := AddField(tx, nil, uid, source.ID, FieldInput{
			Field: "ref", Type: "lookup", Label: "引用", Sort: 4,
			Relation: &RelationInput{
				TargetEntityID: lookupChild.ID,
				RelationName:   "引用",
				TitleField:     "",
			},
		})
		if err != nil {
			return err
		}
		sourceDetail, err := GetEntity(tx, source.ID)
		if err != nil {
			return err
		}
		var lookupRelationID int64
		for _, relation := range sourceDetail.Relations {
			if relation.FieldID == refField.ID {
				lookupRelationID = relation.ID
				break
			}
		}
		lookupTemplate, err := SaveEntityTemplate(tx, uid, source.ID, EntityTemplateSaveInput{
			Name: fmt.Sprintf("模板空标题-%d", suffix),
			Selection: EntityTemplateSelection{
				FieldIDs:    []int64{refField.ID},
				RelationIDs: []int64{lookupRelationID},
			},
		})
		if err != nil {
			return err
		}
		lookupPreview, err := PreviewEntityTemplateInstantiation(
			tx,
			lookupTemplate.ID,
			EntityTemplateInstantiateInput{
				Name:    "空标题模板实例",
				APIName: fmt.Sprintf("template_empty_title_instance_%d", suffix),
				RelationTargets: map[string]string{
					lookupChild.APIName: lookupChild.APIName,
				},
			},
		)
		if err != nil {
			return err
		}
		if !lookupPreview.Valid {
			return fmt.Errorf("empty title_field preview = %+v", lookupPreview)
		}

		copyChild, err := CreateEntity(tx, uid, CreateInput{
			Name:    "复制绑定明细子实体",
			APIName: fmt.Sprintf("template_child_copy_%d", suffix),
		})
		if err != nil {
			return err
		}
		if _, err := AddField(tx, nil, uid, copyChild.ID, FieldInput{
			Field: "amount", Type: "number", Label: "金额", Sort: 1,
		}); err != nil {
			return err
		}
		copyInput := EntityTemplateInstantiateInput{
			Name:    "依赖结构复制",
			APIName: fmt.Sprintf("template_dependency_copy_%d", suffix),
			RelationTargets: map[string]string{
				child.APIName:       copyChild.APIName,
				lookupChild.APIName: lookupChild.APIName,
			},
		}
		copyPreview, err := PreviewEntityStructureCopy(tx, source.ID, copyInput)
		if err != nil {
			return err
		}
		if !copyPreview.Valid {
			return fmt.Errorf("dependency structure copy preview = %+v", copyPreview)
		}
		if _, err := CopyEntityStructure(tx, uid, source.ID, copyInput); err != nil {
			return err
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("template dependency postgres test error = %v", err)
	}
}

func TestEntityTemplateValidationIdentifiersAndDisabledFormulaAgainstPostgres(
	t *testing.T,
) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback template validation semantics test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		uid := int64(1)

		writebackTarget, err := CreateEntity(tx, uid, CreateInput{
			Name:       "模板回写目标",
			APIName:    fmt.Sprintf("template_writeback_target_%d", suffix),
			TitleField: "code",
		})
		if err != nil {
			return err
		}
		if _, err := AddField(tx, nil, uid, writebackTarget.ID, FieldInput{
			Field: "code", Type: "input", Label: "编码", Sort: 1,
		}); err != nil {
			return err
		}
		writebackSource, err := CreateEntity(tx, uid, CreateInput{
			Name:    "模板回写来源",
			APIName: fmt.Sprintf("template_writeback_source_%d", suffix),
		})
		if err != nil {
			return err
		}
		sourceField, err := AddField(tx, nil, uid, writebackSource.ID, FieldInput{
			Field: "source", Type: "number", Label: "来源值", Sort: 2,
		})
		if err != nil {
			return err
		}
		calcField, err := AddField(tx, nil, uid, writebackSource.ID, FieldInput{
			Field: "calc", Type: "number", Label: "计算值", Sort: 1,
			FormulaJSON: map[string]any{
				"expression":      "source + 1",
				"result_type":     "number",
				"formula_version": 1,
			},
		})
		if err != nil {
			return err
		}
		writebackField, err := AddField(tx, nil, uid, writebackSource.ID, FieldInput{
			Field: "copied_code", Type: "input", Label: "历史编码", Sort: 2,
		})
		if err != nil {
			return err
		}
		refField, err := AddField(tx, nil, uid, writebackSource.ID, FieldInput{
			Field: "ref", Type: "lookup", Label: "关联", Sort: 3,
			Relation: &RelationInput{
				TargetEntityID: writebackTarget.ID,
				RelationName:   "回写目标",
				TitleField:     "code",
				WritebackJSON: map[string]any{
					"copied_code": "code",
				},
			},
		})
		if err != nil {
			return err
		}
		writebackDetail, err := GetEntity(tx, writebackSource.ID)
		if err != nil {
			return err
		}
		var refRelationID int64
		for _, relation := range writebackDetail.Relations {
			if relation.FieldID == refField.ID {
				refRelationID = relation.ID
				break
			}
		}
		if refRelationID == 0 {
			return errors.New("writeback relation missing")
		}
		writebackTemplate, err := SaveEntityTemplate(
			tx,
			uid,
			writebackSource.ID,
			EntityTemplateSaveInput{
				Name: fmt.Sprintf("模板稳定标识-%d", suffix),
				Selection: EntityTemplateSelection{
					FieldIDs:    []int64{calcField.ID, sourceField.ID, writebackField.ID, refField.ID},
					RelationIDs: []int64{refRelationID},
				},
			},
		)
		if err != nil {
			return err
		}
		writebackInput := EntityTemplateInstantiateInput{
			Name:    "模板稳定标识实例",
			APIName: fmt.Sprintf("template_writeback_instance_%d", suffix),
			RelationTargets: map[string]string{
				writebackTarget.APIName: writebackTarget.APIName,
			},
		}
		writebackPreview, err := PreviewEntityTemplateInstantiation(
			tx, writebackTemplate.ID, writebackInput,
		)
		if err != nil {
			return err
		}
		if !writebackPreview.Valid {
			return fmt.Errorf("writeback identifier preview = %+v", writebackPreview)
		}
		if _, err := InstantiateEntityTemplate(
			tx, uid, writebackTemplate.ID, writebackInput,
		); err != nil {
			return err
		}

		disabledSource, err := CreateEntity(tx, uid, CreateInput{
			Name:    "停用公式来源",
			APIName: fmt.Sprintf("template_disabled_source_%d", suffix),
		})
		if err != nil {
			return err
		}
		amountField, err := AddField(tx, nil, uid, disabledSource.ID, FieldInput{
			Field: "amount", Type: "number", Label: "金额", Sort: 2,
		})
		if err != nil {
			return err
		}
		totalField, err := AddField(tx, nil, uid, disabledSource.ID, FieldInput{
			Field: "total", Type: "number", Label: "合计", Sort: 1,
			FormulaJSON: map[string]any{
				"expression":      "amount",
				"result_type":     "number",
				"formula_version": 1,
			},
		})
		if err != nil {
			return err
		}
		if err := tx.Model(&model.EntityField{}).
			Where("id IN ?", []int64{amountField.ID, totalField.ID}).
			Update("status", model.FieldStatusDisabled).Error; err != nil {
			return err
		}
		disabledTemplate, err := SaveEntityTemplate(
			tx,
			uid,
			disabledSource.ID,
			EntityTemplateSaveInput{
				Name: fmt.Sprintf("模板停用公式-%d", suffix),
				Selection: EntityTemplateSelection{
					FieldIDs: []int64{totalField.ID, amountField.ID},
				},
			},
		)
		if err != nil {
			return err
		}
		disabledInput := EntityTemplateInstantiateInput{
			Name:    "模板停用公式实例",
			APIName: fmt.Sprintf("template_disabled_instance_%d", suffix),
		}
		disabledPreview, err := PreviewEntityTemplateInstantiation(
			tx, disabledTemplate.ID, disabledInput,
		)
		if err != nil {
			return err
		}
		if !disabledPreview.Valid {
			return fmt.Errorf("disabled formula preview = %+v", disabledPreview)
		}
		disabledInstance, err := InstantiateEntityTemplate(
			tx, uid, disabledTemplate.ID, disabledInput,
		)
		if err != nil {
			return err
		}
		disabledDetail, err := GetEntity(tx, disabledInstance.EntityID)
		if err != nil {
			return err
		}
		createdDisabled := make(map[string]model.EntityField, len(disabledDetail.Fields))
		for _, field := range disabledDetail.Fields {
			createdDisabled[field.Field] = field
		}
		for _, name := range []string{"amount", "total"} {
			if createdDisabled[name].Status != model.FieldStatusDisabled {
				return fmt.Errorf(
					"disabled formula field %s = %+v",
					name, createdDisabled[name],
				)
			}
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("template validation postgres test error = %v", err)
	}
}

func templateHasIssue(issues []EntityTemplateIssue, code string) bool {
	for _, issue := range issues {
		if issue.Code == code {
			return true
		}
	}
	return false
}
