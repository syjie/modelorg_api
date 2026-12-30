package entity

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func TestImportDefinitionRollsBackAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	suffix := time.Now().UnixNano()
	apiName := fmt.Sprintf("rollback_import_%d", suffix)
	csvData := []byte(strings.Join([]string{
		"\ufeff,对象,事务回滚实体",
		fmt.Sprintf(",API 名称,%s", apiName),
		",,,",
		"No,字段名称,字段ApiName,字段类型,是否必填,选项值,关联对象ApiName,字段提示信息",
		"1,说明,RollbackField__c,单行文本,否,,,导入回滚检查",
	}, "\n"))

	callbackName := fmt.Sprintf("entity_import_rollback_%d", suffix)
	injected := false
	injectedEntityID := int64(0)
	if err := db.Callback().Create().Before("gorm:create").Register(
		callbackName,
		func(tx *gorm.DB) {
			if injected || tx.Statement == nil || tx.Statement.Schema == nil ||
				tx.Statement.Schema.Table != (model.EntityField{}).TableName() {
				return
			}
			field, ok := tx.Statement.Dest.(*model.EntityField)
			if !ok {
				return
			}
			injected = true
			injectedEntityID = field.EntityID
			tx.AddError(fmt.Errorf("injected field write failure"))
		},
	); err != nil {
		t.Fatalf("register create callback: %v", err)
	}
	defer func() {
		if err := db.Callback().Create().Remove(callbackName); err != nil {
			t.Errorf("remove create callback: %v", err)
		}
	}()

	if _, err := ImportDefinition(
		db,
		1,
		"objects.csv",
		bytes.NewReader(csvData),
		nil,
	); err == nil {
		t.Fatal("ImportDefinition succeeded after injected field failure")
	}
	if !injected || injectedEntityID == 0 {
		t.Fatalf("field failure was not injected: %v / %d", injected, injectedEntityID)
	}
	for name, query := range map[string]*gorm.DB{
		"entity":   db.Model(&model.Entity{}).Where("api_name = ?", apiName),
		"field":    db.Model(&model.EntityField{}).Where("entity_id = ?", injectedEntityID),
		"layout":   db.Model(&model.EntityLayout{}).Where("entity_id = ?", injectedEntityID),
		"relation": db.Model(&model.EntityRelation{}).Where("entity_id = ?", injectedEntityID),
	} {
		var count int64
		if err := query.Count(&count).Error; err != nil {
			t.Fatalf("count %s rows: %v", name, err)
		}
		if count != 0 {
			t.Fatalf("%s left %d rows after failed import", name, count)
		}
	}
}

func TestImportDefinitionRunsUnifiedDesignValidation(t *testing.T) {
	db := openEntityTestDB(t)
	suffix := time.Now().UnixNano()
	apiName := fmt.Sprintf("validate_import_%d", suffix)
	csvData := []byte(strings.Join([]string{
		"\ufeff,对象,统一校验实体",
		fmt.Sprintf(",API 名称,%s", apiName),
		",,,",
		"No,字段名称,字段ApiName,字段类型,是否必填,选项值,关联对象ApiName,字段提示信息",
		"1,破坏校验,broken_type,单行文本,否,,,",
	}, "\n"))

	callbackName := fmt.Sprintf("entity_import_validation_%d", suffix)
	if err := db.Callback().Create().Before("gorm:create").Register(
		callbackName,
		func(tx *gorm.DB) {
			if tx.Statement == nil {
				return
			}
			field, ok := tx.Statement.Dest.(*model.EntityField)
			if ok && field.Label == "破坏校验" {
				field.Type = "unsupported_type"
			}
		},
	); err != nil {
		t.Fatalf("register create callback: %v", err)
	}
	defer func() {
		if err := db.Callback().Create().Remove(callbackName); err != nil {
			t.Errorf("remove create callback: %v", err)
		}
	}()

	if _, err := ImportDefinition(
		db, 1, "objects.csv", bytes.NewReader(csvData), nil,
	); !errors.Is(err, ErrValidateFailed) {
		t.Fatalf("ImportDefinition error = %v, want ErrValidateFailed", err)
	}
	var count int64
	if err := db.Model(&model.Entity{}).
		Where("api_name = ?", apiName).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("invalid imported entity persisted: %d rows", count)
	}
}

func TestDefinitionPreviewReportsRelationMatchesAndAllowsRowRepair(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback definition preview repair")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		target := model.Entity{
			Name: "客户", APIName: fmt.Sprintf("preview_target_%d", suffix),
			TitleField: "title", AclMode: model.AclModeAll,
			Status: model.EntityStatusDraft,
		}
		if err := tx.Create(&target).Error; err != nil {
			return err
		}
		apiName := fmt.Sprintf("preview_import_%d", suffix)
		csvData := []byte(strings.Join([]string{
			"\ufeff,对象,预览导入实体",
			fmt.Sprintf(",API 名称,%s", apiName),
			",,,",
			"No,字段名称,字段ApiName,字段类型,是否必填,选项值,关联对象ApiName,字段提示信息",
			"1,客户,Owner__c,查找关联,否,," + target.APIName + ",",
			"2,旧客户,OldOwner__c,查找关联,否,,missing_preview_target,",
		}, "\n"))
		preview, err := PreviewDefinition(
			tx, "objects.csv", bytes.NewReader(csvData),
		)
		if err != nil {
			return fmt.Errorf("preview invalid relation row: %w", err)
		}
		if len(preview.Fields) != 2 || len(preview.Issues) == 0 {
			return fmt.Errorf(
				"preview must retain rows and report issues: %+v", preview,
			)
		}
		if preview.Fields[0].RelationMatch == nil ||
			preview.Fields[0].RelationMatch.Status != "matched" ||
			preview.Fields[0].RelationMatch.EntityID != target.ID ||
			preview.Fields[0].RelationMatch.EntityName != target.Name {
			return fmt.Errorf(
				"matched relation not returned: %+v",
				preview.Fields[0].RelationMatch,
			)
		}
		if preview.Fields[1].RelationMatch == nil ||
			preview.Fields[1].RelationMatch.Status != "missing" ||
			len(preview.Fields[1].Errors) == 0 {
			return fmt.Errorf(
				"missing relation issue not returned: %+v",
				preview.Fields[1],
			)
		}
		edits := &DefinitionImportEdits{
			EntityName:    preview.EntityName,
			EntityAPIName: preview.EntityAPIName,
			Fields:        make([]DefinitionImportFieldEdits, 0, len(preview.Fields)),
		}
		for index, field := range preview.Fields {
			targetName := field.TargetAPIName
			if index == 1 {
				targetName = target.APIName
			}
			edits.Fields = append(edits.Fields, DefinitionImportFieldEdits{
				Row: field.Row, Field: field.Field, Label: field.Label,
				TypeLabel: field.TypeLabel, Required: field.Required,
				Options: field.Options, TargetAPIName: targetName,
				Hint: field.Hint,
			})
		}
		result, err := ImportDefinition(
			tx, 1, "objects.csv", bytes.NewReader(csvData), edits,
		)
		if err != nil {
			return fmt.Errorf("repaired definition import failed: %w", err)
		}
		if result.EntityID <= 0 || result.FieldCount != 2 {
			return fmt.Errorf("unexpected import result: %+v", result)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
}

func TestDefinitionPreviewRepairsEditsAndRevalidates(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback definition preview validation")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		target := model.Entity{
			Name: "客户", APIName: fmt.Sprintf("edit_preview_target_%d", suffix),
			TitleField: "title", AclMode: model.AclModeAll,
			Status: model.EntityStatusDraft,
		}
		if err := tx.Create(&target).Error; err != nil {
			return err
		}
		csvData := []byte(strings.Join([]string{
			"\ufeff,对象,预览重检实体",
			fmt.Sprintf(",API 名称,edit_preview_%d", suffix),
			",,,",
			"No,字段名称,字段ApiName,字段类型,是否必填,选项值,关联对象ApiName,字段提示信息",
			"1,客户,Owner__c,查找关联,否,,missing_target,",
		}, "\n"))
		initial, err := PreviewDefinition(tx, "objects.csv", bytes.NewReader(csvData))
		if err != nil {
			return err
		}
		if len(initial.Issues) != 1 {
			return fmt.Errorf("initial preview issues = %+v", initial.Issues)
		}
		repaired, err := PreviewDefinitionWithEdits(
			tx, "objects.csv", bytes.NewReader(csvData),
			&DefinitionImportEdits{
				EntityName:    initial.EntityName,
				EntityAPIName: initial.EntityAPIName,
				Fields: []DefinitionImportFieldEdits{{
					Row: 5, Field: "Owner__c", Label: "客户全称",
					TypeLabel: "查找关联", Required: false,
					TargetAPIName: target.APIName,
				}},
			},
		)
		if err != nil {
			return err
		}
		if len(repaired.Issues) != 0 ||
			len(repaired.Fields) != 1 ||
			repaired.Fields[0].Label != "客户全称" ||
			repaired.Fields[0].RelationMatch == nil ||
			repaired.Fields[0].RelationMatch.Status != "matched" {
			return fmt.Errorf("repaired preview = %+v", repaired)
		}
		invalid, err := PreviewDefinitionWithEdits(
			tx, "objects.csv", bytes.NewReader(csvData),
			&DefinitionImportEdits{
				EntityName:    initial.EntityName,
				EntityAPIName: initial.EntityAPIName,
				Fields: []DefinitionImportFieldEdits{{
					Row: 5, Field: "", Label: "",
					TypeLabel: "不存在类型", TargetAPIName: "",
				}},
			},
		)
		if err != nil {
			return err
		}
		if len(invalid.Issues) == 0 ||
			len(invalid.Fields) != 1 ||
			len(invalid.Fields[0].Errors) == 0 {
			return fmt.Errorf("invalid preview edits were cleared: %+v", invalid)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
}

func TestLayoutAndPermissionWritesUseUnifiedDesignValidation(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback layout and permission validation")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		current, err := CreateEntity(tx, 1, CreateInput{
			Name: "写入校验", APIName: fmt.Sprintf("write_guard_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		field, err := AddField(tx, nil, 1, current.ID, FieldInput{
			Field: "required_code", Label: "必填项", Type: "input",
			ValidateJSON: map[string]any{"required": true},
		})
		if err != nil {
			return err
		}
		var baselineLayoutCount int64
		if err := tx.Model(&model.EntityLayout{}).
			Where("entity_id = ?", current.ID).Count(&baselineLayoutCount).Error; err != nil {
			return err
		}
		_, err = SaveLayout(tx, 1, current.ID, "new", SaveLayoutInput{
			SchemaJSON: map[string]any{"fields": []map[string]any{{
				"field": field.Field, "visible": false, "width": "full",
			}}},
		})
		if !errors.Is(err, ErrValidateFailed) {
			return fmt.Errorf("hidden required layout error = %v", err)
		}
		var layoutCount int64
		if err := tx.Model(&model.EntityLayout{}).
			Where("entity_id = ?", current.ID).Count(&layoutCount).Error; err != nil {
			return err
		}
		if layoutCount != baselineLayoutCount {
			return fmt.Errorf(
				"invalid layout persisted: before=%d after=%d",
				baselineLayoutCount, layoutCount,
			)
		}

		if err := DisableField(tx, 1, field.ID); err != nil {
			return fmt.Errorf("disable unreferenced field: %w", err)
		}
		_, err = SaveLayout(tx, 1, current.ID, "new", SaveLayoutInput{
			SchemaJSON: map[string]any{"fields": []map[string]any{{
				"field": field.Field, "visible": true, "width": "full",
			}}},
		})
		if !errors.Is(err, ErrLayoutFieldInvalid) {
			return fmt.Errorf("disabled layout field error = %v", err)
		}

		role := model.Role{
			Name: "写入校验角色", Code: fmt.Sprintf("write_guard_%d", suffix),
			Status: 1,
		}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		permissions, err := GetEntityPermissions(tx, current.ID)
		if err != nil {
			return err
		}
		_, err = SaveEntityPermissions(tx, 1, current.ID, SavePermissionsInput{
			ExpectedRevision: permissions.DesignRevision,
			FieldACLEnabled:  true,
			ACLs: []RolePermission{{
				RoleID: role.ID, CanView: true,
			}},
			FieldPermissions: []FieldPermission{{
				RoleID: role.ID, FieldID: field.ID, Access: FieldAccessRead,
			}},
		})
		if !errors.Is(err, ErrValidateFailed) {
			return fmt.Errorf("disabled field permission error = %v", err)
		}
		var aclCount, fieldACLCount int64
		if err := tx.Model(&model.EntityAcl{}).
			Where("entity_id = ?", current.ID).Count(&aclCount).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.EntityFieldAcl{}).
			Where("entity_id = ?", current.ID).Count(&fieldACLCount).Error; err != nil {
			return err
		}
		var entity model.Entity
		if err := tx.First(&entity, current.ID).Error; err != nil {
			return err
		}
		if aclCount != 0 || fieldACLCount != 0 || entity.FieldAclEnabled ||
			entity.DesignRevision != permissions.DesignRevision {
			return fmt.Errorf(
				"invalid permissions persisted: acl=%d field_acl=%d enabled=%t revision=%d",
				aclCount, fieldACLCount, entity.FieldAclEnabled, entity.DesignRevision,
			)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
}

func TestRelationWritesRunUnifiedDesignValidation(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback relation write validation")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		target := model.Entity{
			Name: "关系目标", APIName: fmt.Sprintf("relation_target_%d", suffix),
			TitleField: "title", AclMode: model.AclModeAll,
			Status: model.EntityStatusDraft,
		}
		if err := tx.Create(&target).Error; err != nil {
			return err
		}
		disabledField := model.EntityField{
			EntityID: target.ID, Field: "legacy", Label: "停用字段",
			Type: "input", Status: model.FieldStatusDisabled,
		}
		if err := tx.Create(&disabledField).Error; err != nil {
			return err
		}
		if err := tx.Model(&disabledField).
			Update("status", model.FieldStatusDisabled).Error; err != nil {
			return err
		}
		source := model.Entity{
			Name: "关系来源", APIName: fmt.Sprintf("relation_source_%d", suffix),
			TitleField: "title", AclMode: model.AclModeAll,
			Status: model.EntityStatusDraft,
		}
		if err := tx.Create(&source).Error; err != nil {
			return err
		}
		if _, err := AddField(tx, nil, 1, source.ID, FieldInput{
			Field: "customer", Label: "客户", Type: "lookup",
			Relation: &RelationInput{
				TargetEntityID: target.ID, RelationName: "客户",
				TitleField: "legacy",
			},
		}); !errors.Is(err, ErrValidateFailed) {
			return fmt.Errorf("invalid add relation error = %v", err)
		}
		var added int64
		if err := tx.Model(&model.EntityField{}).
			Where("entity_id = ? AND field = ?", source.ID, "customer").
			Count(&added).Error; err != nil {
			return err
		}
		if added != 0 {
			return errors.New("invalid relation field was persisted")
		}
		field, err := AddField(tx, nil, 1, source.ID, FieldInput{
			Field: "customer", Label: "客户", Type: "lookup",
			Relation: &RelationInput{
				TargetEntityID: target.ID, RelationName: "客户",
				TitleField: "title",
			},
		})
		if err != nil {
			return fmt.Errorf("valid relation add: %w", err)
		}
		if err := UpdateField(tx, nil, 1, field.ID, FieldUpdateInput{
			Label: "客户", ValidateJSON: field.ValidateJSON,
			PropsJSON: field.PropsJSON, DefaultSource: field.DefaultSource,
			Sort: field.Sort,
			Relation: &RelationInput{
				TargetEntityID: target.ID, RelationName: "客户",
				TitleField: "legacy",
			},
		}); !errors.Is(err, ErrValidateFailed) {
			return fmt.Errorf("invalid update relation error = %v", err)
		}
		var relation model.EntityRelation
		if err := tx.Where("field_id = ?", field.ID).
			First(&relation).Error; err != nil {
			return err
		}
		if relation.TitleField == "legacy" {
			return errors.New("invalid relation update was persisted")
		}
		if err := SyncFields(tx, 1, source.ID, []FieldSyncSpec{{
			Field: "blocked_sync", Label: "同步关系", Type: "lookup",
			Relation: &RelationInput{
				TargetEntityID: target.ID, RelationName: "同步关系",
				DisplayFieldsJSON: []string{"legacy"},
			},
		}}); !errors.Is(err, ErrValidateFailed) {
			return fmt.Errorf("invalid sync relation error = %v", err)
		}
		var synced int64
		if err := tx.Model(&model.EntityField{}).
			Where("entity_id = ? AND field = ?", source.ID, "blocked_sync").
			Count(&synced).Error; err != nil {
			return err
		}
		if synced != 0 {
			return errors.New("invalid synced relation was persisted")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
}
