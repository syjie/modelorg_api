package entity

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func TestLookupLiveDisplayAndCopyAgainstPostgres(t *testing.T) {
	tx := openEntityTestDB(t).Begin()
	defer tx.Rollback()
	create := func(name string, inputs ...FieldInput) *EntityDetail {
		t.Helper()
		current, err := CreateEntity(tx, 1, CreateInput{
			Name: name, APIName: fmt.Sprintf("lookup_%s_%d", name, time.Now().UnixNano()), AclMode: model.AclModeAll,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, input := range inputs {
			if _, err := AddField(tx, nil, 1, current.ID, input); err != nil {
				t.Fatal(err)
			}
		}
		if name == "source" {
			graph, err := GetRelationGraph(tx, current.ID)
			if err != nil || len(graph.Edges) != 1 || graph.Edges[0].ReferenceCount != 0 {
				t.Fatalf("draft relation graph: %+v %v", graph, err)
			}
		}
		if _, err := PublishEntity(tx, tx, 1, current.ID, false); err != nil {
			t.Fatal(err)
		}
		detail, err := GetEntity(tx, current.ID)
		if err != nil {
			t.Fatal(err)
		}
		return detail
	}
	target := create("target", FieldInput{Field: "name", Type: "input", Label: "名称"},
		FieldInput{Field: "place", Type: "location", Label: "位置"},
		FieldInput{Field: "note", Type: "input", Label: "备注"})
	source := create("source", FieldInput{Field: "copied", Type: "input", Label: "历史备注"},
		FieldInput{Field: "category", Type: "lookup", Label: "分类", Relation: &RelationInput{
			TargetEntityID: target.Entity.ID, RelationName: "分类", TitleField: "name",
			DisplayFieldsJSON: []string{"note"}, WritebackJSON: map[string]any{"copied": "note"},
		}})
	targetID, err := CreateRecord(tx, target.Entity, target.Fields, 1, 1, true, map[string]any{"name": "分类甲", "note": "旧备注"})
	if err != nil {
		t.Fatal(err)
	}
	data := map[string]any{"category": targetID}
	sourceID, err := CreateRecord(tx, source.Entity, source.Fields, 1, 1, true, data)
	if err != nil {
		t.Fatal(err)
	}
	check := func(status int, expected string) {
		t.Helper()
		if err := tx.Table(EntityTableName(target.Entity.APIName)).Where("id = ?", targetID).
			Updates(map[string]any{"note": "新备注", "status": status}).Error; err != nil {
			t.Fatal(err)
		}
		row, err := GetRecord(tx, source.Entity, source.Fields, source.Relations, sourceID, 1, 1, true)
		if err != nil || row["copied"] != "旧备注" || !strings.Contains(fmt.Sprint(row["category_title"]), expected) {
			t.Errorf("lookup row = %+v, %v", row, err)
		}
		page, err := PreviewRelationCandidates(tx, source.Entity.ID, source.Relations[0].ID, 1, 1, true, "", 1, 10)
		if err != nil || page.Records.Total != int64(status) {
			t.Errorf("lookup candidates = %+v, %v", page, err)
		}
	}
	check(1, "新备注")
	if err := tx.Model(source.Entity).Update("field_acl_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewRelationCandidates(tx, source.Entity.ID, source.Relations[0].ID, 2, 1, false, "", 1, 10); !errors.Is(err, ErrNoPermission) {
		t.Errorf("hidden source returned candidates: %v", err)
	}
	if err := tx.Model(source.Entity).Update("field_acl_enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	for _, bad := range []any{[]any{}, map[string]any{}, map[string]any{"op": "unknown", "value": "新备注"}} {
		rel := source.Relations[0]
		rel.FieldFiltersJSON = model.JSONObject{"note": bad}
		result, err := ValidateEntityDesign(tx, source.Entity.ID, &EntityDesignCandidate{Relations: &[]model.EntityRelation{rel}})
		if err != nil || result.Counts["error"] == 0 {
			t.Errorf("invalid filter accepted: %v, %v", bad, err)
		}
		if err := tx.Model(&rel).Update("field_filters_json", rel.FieldFiltersJSON).Error; err != nil {
			t.Fatal(err)
		}
		if err := validateLookupReferences(tx, source.Entity, source.Fields, 1, 1, true, data); !errors.Is(err, ErrValidateFailed) {
			t.Errorf("invalid filter allowed known ID: %v, %v", bad, err)
		}
	}
	if err := tx.Model(&source.Relations[0]).Update("field_filters_json", model.JSONObject{}).Error; err != nil {
		t.Fatal(err)
	}
	invalid := source.Relations[0]
	invalid.TitleField = "place"
	invalid.DisplayFieldsJSON = []string{"place"}
	invalid.SortJSON = model.JSONObject{"field": "place"}
	result, err := ValidateEntityDesign(tx, source.Entity.ID, &EntityDesignCandidate{Relations: &[]model.EntityRelation{invalid}})
	if err != nil || result.Counts["error"] < 3 {
		t.Errorf("multi-column field allowed in lookup: %+v, %v", result, err)
	}
	if err := tx.Model(target.Entity).Update("field_acl_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	if err := validateLookupReferences(tx, source.Entity, source.Fields, 2, 1, false, data); !errors.Is(err, ErrNoPermission) {
		t.Errorf("known ID bypassed hidden lookup title: %v", err)
	}
	if err := tx.Model(target.Entity).Update("field_acl_enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	check(0, "[受限记录]")
	if _, err := CreateRecord(tx, source.Entity, source.Fields, 1, 1, true, data); !errors.Is(err, ErrValidateFailed) {
		t.Fatalf("disabled target accepted: %v", err)
	}
}

func TestLookupWritebackLegacyOperatorAgainstPostgres(t *testing.T) {
	tx := openEntityTestDB(t).Begin()
	defer tx.Rollback()
	create := func(name string, inputs ...FieldInput) *EntityDetail {
		t.Helper()
		current, err := CreateEntity(tx, 1, CreateInput{
			Name: name, APIName: fmt.Sprintf("legacy_op_%s_%d", name, time.Now().UnixNano()),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, input := range inputs {
			if _, err := AddField(tx, nil, 1, current.ID, input); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := PublishEntity(tx, tx, 1, current.ID, false); err != nil {
			t.Fatal(err)
		}
		detail, err := GetEntity(tx, current.ID)
		if err != nil {
			t.Fatal(err)
		}
		return detail
	}
	target := create("target",
		FieldInput{Field: "name", Type: "input", Label: "名称"},
		FieldInput{Field: "amount", Type: "number", Label: "金额"},
	)
	source := create("source",
		FieldInput{Field: "total", Type: "number", Label: "累计"},
		FieldInput{Field: "category", Type: "lookup", Label: "分类", Relation: &RelationInput{
			TargetEntityID: target.Entity.ID, RelationName: "分类", TitleField: "name",
			WritebackJSON: map[string]any{
				"total": map[string]any{
					"source": "amount", "source_field": "amount", "operator": "increase",
				},
			},
		}},
	)
	targetID, err := CreateRecord(
		tx, target.Entity, target.Fields, 1, 1, true,
		map[string]any{"name": "甲", "amount": "0.2"},
	)
	if err != nil {
		t.Fatal(err)
	}
	sourceID, err := CreateRecord(
		tx, source.Entity, source.Fields, 1, 1, true,
		map[string]any{"category": targetID, "total": "0.1"},
	)
	if err != nil {
		t.Fatal(err)
	}
	row, err := GetRecord(tx, source.Entity, source.Fields, source.Relations, sourceID, 1, 1, true)
	if err != nil || row["total"] != "0.3" {
		t.Fatalf("increased lookup writeback = %#v, %v", row["total"], err)
	}
}

func TestLookupWritebackDesignRejectsInvalidMappingsAgainstPostgres(t *testing.T) {
	tx := openEntityTestDB(t)
	rollback := errors.New("rollback lookup writeback validation")
	err := tx.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		target, err := CreateEntity(tx, 1, CreateInput{
			Name: "回写来源", APIName: fmt.Sprintf("wb_target_%d", suffix), AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		targetInputs := []FieldInput{
			{Field: "code", Type: "input", Label: "编码"},
			{Field: "amount", Type: "number", Label: "金额"},
			{Field: "members", Type: "member", Label: "成员", PropsJSON: map[string]any{"multiple": true}},
			{Field: "disabled", Type: "input", Label: "停用字段"},
		}
		var disabledID int64
		for _, input := range targetInputs {
			field, addErr := AddField(tx, nil, 1, target.ID, input)
			if addErr != nil {
				return addErr
			}
			if input.Field == "disabled" {
				disabledID = field.ID
			}
		}
		if err := DisableField(tx, 1, disabledID); err != nil {
			return err
		}

		source, err := CreateEntity(tx, 1, CreateInput{
			Name: "回写目标", APIName: fmt.Sprintf("wb_source_%d", suffix), AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		for _, input := range []FieldInput{
			{Field: "label_text", Type: "input", Label: "名称"},
			{Field: "total", Type: "number", Label: "合计"},
			{Field: "serial_no", Type: "serial", Label: "流水号"},
		} {
			if _, err := AddField(tx, nil, 1, source.ID, input); err != nil {
				return err
			}
		}
		valid := &RelationInput{
			TargetEntityID: target.ID, RelationName: "来源", TitleField: "code",
			WritebackJSON: map[string]any{"label_text": "code"},
		}
		lookupField, err := AddField(tx, nil, 1, source.ID, FieldInput{
			Field: "source_ref", Type: "lookup", Label: "来源", Relation: valid,
		})
		if err != nil {
			return err
		}
		detail, err := GetEntity(tx, source.ID)
		if err != nil {
			return err
		}
		relation := detail.Relations[0]
		cases := []struct {
			name   string
			target string
			source string
			rule   string
		}{
			{"类型不兼容", "total", "code", "relation.writeback_type_incompatible"},
			{"来源缺失", "label_text", "missing", "relation.writeback_source_missing"},
			{"来源停用", "label_text", "disabled", "relation.writeback_source_disabled"},
			{"多值来源", "label_text", "members", "relation.writeback_source_invalid"},
			{"只读目标", "serial_no", "code", "relation.writeback_target_readonly"},
		}
		for index, test := range cases {
			candidate := relation
			candidate.WritebackJSON = model.JSONObject{test.target: test.source}
			result, validateErr := ValidateEntityDesign(tx, source.ID, &EntityDesignCandidate{
				Relations: &[]model.EntityRelation{candidate},
			})
			if validateErr != nil {
				return fmt.Errorf("%s validate design: %w", test.name, validateErr)
			}
			found := false
			for _, issue := range result.Issues {
				if issue.Severity == "error" && issue.Rule == test.rule {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("%s issues = %+v, want %s", test.name, result.Issues, test.rule)
			}
			if _, addErr := AddField(tx, nil, 1, source.ID, FieldInput{
				Field: "invalid_" + fmt.Sprint(index), Type: "lookup", Label: test.name,
				Relation: &RelationInput{
					TargetEntityID: target.ID, RelationName: test.name, TitleField: "code",
					WritebackJSON: map[string]any{test.target: test.source},
				},
			}); !errors.Is(addErr, ErrValidateFailed) {
				return fmt.Errorf("%s AddField error = %v, want ErrValidateFailed", test.name, addErr)
			}
		}
		updateErr := UpdateField(tx, nil, 1, lookupField.ID, FieldUpdateInput{
			Label: lookupField.Label, ValidateJSON: lookupField.ValidateJSON,
			OptionsJSON: lookupField.OptionsJSON, PropsJSON: lookupField.PropsJSON,
			DefaultSource: lookupField.DefaultSource, Sort: lookupField.Sort,
			Relation: &RelationInput{
				ID: relation.ID, TargetEntityID: target.ID, RelationName: "来源", TitleField: "code",
				WritebackJSON: map[string]any{"total": "code"},
			},
		})
		if !errors.Is(updateErr, ErrValidateFailed) {
			return fmt.Errorf("UpdateField error = %v, want ErrValidateFailed", updateErr)
		}
		syncErr := SyncFields(tx, 1, source.ID, []FieldSyncSpec{{
			Field: lookupField.Field, Label: lookupField.Label, Type: "lookup",
			Sort: lookupField.Sort,
			Relation: &RelationInput{
				ID: relation.ID, TargetEntityID: target.ID,
				RelationName: "来源", TitleField: "code",
				WritebackJSON: map[string]any{"total": "code"},
			},
		}})
		if !errors.Is(syncErr, ErrValidateFailed) {
			return fmt.Errorf("SyncFields error = %v, want ErrValidateFailed", syncErr)
		}
		if err := tx.Model(&model.EntityRelation{}).
			Where("id = ?", relation.ID).
			Update("writeback_json", model.JSONObject{"total": "code"}).Error; err != nil {
			return err
		}
		if _, publishErr := PublishEntity(tx, tx, 1, source.ID, false); !errors.Is(
			publishErr, ErrEntityDesignInvalid,
		) {
			return fmt.Errorf(
				"PublishEntity error = %v, want ErrEntityDesignInvalid",
				publishErr,
			)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("lookup writeback design validation: %v", err)
	}
}

func TestLookupRuntimeRevalidatesWritebackMetadataAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback lookup runtime writeback validation")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		target, err := CreateEntity(tx, 1, CreateInput{
			Name: "运行时回写来源", APIName: fmt.Sprintf("wb_runtime_target_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		var disabledID int64
		for _, input := range []FieldInput{
			{Field: "code", Type: "input", Label: "编码"},
			{Field: "members", Type: "member", Label: "成员", PropsJSON: map[string]any{"multiple": true}},
			{Field: "disabled", Type: "input", Label: "停用字段"},
		} {
			field, addErr := AddField(tx, nil, 1, target.ID, input)
			if addErr != nil {
				return addErr
			}
			if input.Field == "disabled" {
				disabledID = field.ID
			}
		}
		if err := DisableField(tx, 1, disabledID); err != nil {
			return err
		}
		if _, err := PublishEntity(tx, tx, 1, target.ID, false); err != nil {
			return err
		}
		source, err := CreateEntity(tx, 1, CreateInput{
			Name: "运行时回写目标", APIName: fmt.Sprintf("wb_runtime_source_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		for _, input := range []FieldInput{
			{Field: "copied", Type: "input", Label: "复制值"},
			{Field: "total", Type: "number", Label: "数字"},
		} {
			if _, err := AddField(tx, nil, 1, source.ID, input); err != nil {
				return err
			}
		}
		if _, err := AddField(tx, nil, 1, source.ID, FieldInput{
			Field: "source_ref", Type: "lookup", Label: "来源",
			Relation: &RelationInput{
				TargetEntityID: target.ID, RelationName: "来源", TitleField: "code",
				WritebackJSON: map[string]any{"copied": "code"},
			},
		}); err != nil {
			return err
		}
		if _, err := PublishEntity(tx, tx, 1, source.ID, false); err != nil {
			return err
		}
		targetDetail, err := GetEntity(tx, target.ID)
		if err != nil {
			return err
		}
		targetRecordID, err := CreateRecord(
			tx, targetDetail.Entity, targetDetail.Fields, 1, 1, true,
			map[string]any{"code": "ABC"},
		)
		if err != nil {
			return err
		}
		sourceDetail, err := GetEntity(tx, source.ID)
		if err != nil {
			return err
		}
		validID, err := CreateRecord(
			tx, sourceDetail.Entity, sourceDetail.Fields, 1, 1, true,
			map[string]any{"source_ref": targetRecordID},
		)
		if err != nil {
			return err
		}
		validRow, err := GetRecord(
			tx, sourceDetail.Entity, sourceDetail.Fields, sourceDetail.Relations,
			validID, 1, 1, true,
		)
		if err != nil {
			return err
		}
		if validRow["copied"] != "ABC" {
			return fmt.Errorf("valid writeback copied = %#v, want ABC", validRow["copied"])
		}
		relation := sourceDetail.Relations[0]
		cases := []struct {
			name   string
			target string
			source string
		}{
			{"系统物理列", "copied", "id"},
			{"来源停用", "copied", "disabled"},
			{"来源多值", "copied", "members"},
			{"来源不存在", "copied", "missing"},
			{"类型不兼容", "total", "code"},
		}
		for _, test := range cases {
			if err := tx.Model(&relation).Update(
				"writeback_json", model.JSONObject{test.target: test.source},
			).Error; err != nil {
				return err
			}
			_, createErr := CreateRecord(
				tx, sourceDetail.Entity, sourceDetail.Fields, 1, 1, true,
				map[string]any{"source_ref": targetRecordID},
			)
			if !errors.Is(createErr, ErrValidateFailed) {
				return fmt.Errorf(
					"%s CreateRecord error = %v, want ErrValidateFailed",
					test.name, createErr,
				)
			}
		}
		if err := tx.Model(&relation).Update(
			"writeback_json", model.JSONObject{"copied": "code"},
		).Error; err != nil {
			return err
		}
		role := model.Role{
			Name: "回写来源字段权限", Code: fmt.Sprintf("wbr%d", suffix%100000000), Status: 1,
		}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		user := model.User{
			Username: fmt.Sprintf("writeback_user_%d", suffix), Nickname: "回写用户",
			Status: model.UserStatusEnabled,
		}
		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.UserRole{
			UserID: user.ID, RoleID: role.ID,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityAcl{
			EntityID: target.ID, RoleID: role.ID, CanView: true,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Entity{}).Where("id = ?", target.ID).
			Update("field_acl_enabled", true).Error; err != nil {
			return err
		}
		_, createErr := CreateRecord(
			tx, sourceDetail.Entity, sourceDetail.Fields, user.ID, user.DeptID, false,
			map[string]any{"source_ref": targetRecordID},
		)
		if !errors.Is(createErr, ErrNoPermission) {
			return fmt.Errorf(
				"hidden writeback source CreateRecord error = %v, want ErrNoPermission",
				createErr,
			)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("lookup runtime writeback validation: %v", err)
	}
}
