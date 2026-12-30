package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
)

func TestPreviewIdentityIntersectionAndAuthorizationAgainstPostgres(t *testing.T) {
	tx := openAdvancedFlowTestDB(t).Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	suffix := time.Now().UnixNano()
	newUser := func(name string, deptID int64, super bool, status int) model.User {
		t.Helper()
		user := model.User{
			Username: fmt.Sprintf("%s_%d", name, suffix),
			Nickname: name, DeptID: deptID, IsSuper: super, Status: status,
		}
		if err := tx.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
		if status == model.UserStatusDisabled {
			if err := tx.Model(&user).Update("status", status).Error; err != nil {
				t.Fatal(err)
			}
		}
		return user
	}
	newRole := func(user model.User, label string) int64 {
		t.Helper()
		roleID := suffix + int64(len(label)) + user.ID
		if err := tx.Table("ya_user_role").Create(map[string]any{
			"user_id": user.ID, "role_id": roleID,
		}).Error; err != nil {
			t.Fatal(err)
		}
		return roleID
	}
	manager := newUser("preview_manager", 7101, false, model.UserStatusEnabled)
	identity := newUser("preview_identity", 7101, false, model.UserStatusEnabled)
	other := newUser("preview_other", 7199, false, model.UserStatusEnabled)
	disabled := newUser("preview_disabled", 7101, false, model.UserStatusDisabled)
	super := newUser("preview_super", 7101, true, model.UserStatusEnabled)
	managerRole := newRole(manager, "manager")
	identityRole := newRole(identity, "identity")
	if err := tx.Table("ya_user_role").Create(map[string]any{
		"user_id": disabled.ID, "role_id": identityRole,
	}).Error; err != nil {
		t.Fatal(err)
	}

	target, err := entity.CreateEntity(tx, manager.ID, entity.CreateInput{
		Name: "预览候选目标", APIName: fmt.Sprintf("preview_target_%d", suffix),
		AclMode: model.AclModePrivate,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Model(target).Update("field_acl_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	titleField, err := entity.AddField(tx, nil, manager.ID, target.ID, entity.FieldInput{
		Field: "name", Label: "名称", Type: "input", Sort: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	secretField, err := entity.AddField(tx, nil, manager.ID, target.ID, entity.FieldInput{
		Field: "secret", Label: "内部值", Type: "input", Sort: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entity.PublishEntity(tx, tx, manager.ID, target.ID, false); err != nil {
		t.Fatal(err)
	}
	for _, grant := range []model.EntityAcl{
		{EntityID: target.ID, RoleID: managerRole, CanView: true, CanCreate: true},
		{EntityID: target.ID, RoleID: identityRole, CanView: true, CanCreate: true},
	} {
		if err := tx.Create(&grant).Error; err != nil {
			t.Fatal(err)
		}
	}
	fieldGrants := []model.EntityFieldAcl{
		{EntityID: target.ID, RoleID: managerRole, FieldID: titleField.ID, Access: entity.FieldAccessRead},
		{EntityID: target.ID, RoleID: managerRole, FieldID: secretField.ID, Access: entity.FieldAccessRead},
		{EntityID: target.ID, RoleID: identityRole, FieldID: titleField.ID, Access: entity.FieldAccessRead},
		{EntityID: target.ID, RoleID: identityRole, FieldID: secretField.ID, Access: entity.FieldAccessHidden},
	}
	if err := tx.Create(&fieldGrants).Error; err != nil {
		t.Fatal(err)
	}
	table := entity.EntityTableName(target.APIName)
	for index := range 3 {
		row := map[string]any{
			"title":  fmt.Sprintf("候选-%d", index+1),
			"name":   fmt.Sprintf("候选-%d", index+1),
			"secret": fmt.Sprintf("秘密-%d", index+1),
			"owner":  identity.ID, "owner_dept": identity.DeptID, "is_deleted": 0,
		}
		if err := tx.Table(table).Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	source, err := entity.CreateEntity(tx, manager.ID, entity.CreateInput{
		Name: "预览候选来源", APIName: fmt.Sprintf("preview_source_%d", suffix),
		AclMode: model.AclModeAll,
	})
	if err != nil {
		t.Fatal(err)
	}
	lookupField, err := entity.AddField(tx, nil, manager.ID, source.ID, entity.FieldInput{
		Field: "target_ref", Label: "目标", Type: "lookup", Sort: 1,
		Relation: &entity.RelationInput{
			TargetEntityID: target.ID, RelationName: "目标", TitleField: "name",
			DisplayFieldsJSON: []string{"name", "secret"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entity.PublishEntity(tx, tx, manager.ID, source.ID, false); err != nil {
		t.Fatal(err)
	}
	var relation model.EntityRelation
	if err := tx.Where("entity_id = ? AND field_id = ?", source.ID, lookupField.ID).
		First(&relation).Error; err != nil {
		t.Fatal(err)
	}
	managerActor := Actor{UID: manager.ID, DeptID: manager.DeptID}
	flow, err := CreateDefinition(tx, managerActor, CreateDefinitionInput{
		Name: "预览权限交集", APIName: fmt.Sprintf("preview_lookup_%d", suffix),
		FormMode: model.FlowFormModeReference, EntityID: source.ID,
		Type: model.FlowKindApproval,
	})
	if err != nil {
		t.Fatal(err)
	}
	flowID := flow.Definition.ID
	input := PreviewLookupInput{RelationID: relation.ID, Page: 1, Limit: 20}
	input.IdentityUID = identity.ID

	hiddenByOperatorScope, err := PreviewFlowLookupCandidates(
		tx, managerActor, flowID, input,
	)
	if err != nil {
		t.Fatal(err)
	}
	if hiddenByOperatorScope.Records.Total != 0 || len(hiddenByOperatorScope.Records.List) != 0 {
		t.Fatalf("identity switch expanded private records: %+v", hiddenByOperatorScope)
	}
	superResult, err := PreviewFlowLookupCandidates(
		tx, Actor{UID: super.ID, DeptID: super.DeptID, IsSuper: true}, flowID, input,
	)
	if err != nil {
		t.Fatal(err)
	}
	if superResult.Records.Total != 3 || len(superResult.Records.List) != 3 {
		t.Fatalf("super lookup total = %+v", superResult.Records)
	}
	for _, row := range superResult.Records.List {
		if _, leaked := row["secret"]; leaked {
			t.Fatalf("selected identity field restriction leaked secret: %+v", row)
		}
	}

	if err := tx.Model(&model.Entity{}).Where("id = ?", target.ID).
		Update("acl_mode", model.AclModeAll).Error; err != nil {
		t.Fatal(err)
	}
	intersected, err := PreviewFlowLookupCandidates(tx, managerActor, flowID, input)
	if err != nil {
		t.Fatal(err)
	}
	if intersected.Records.Total != 3 || len(intersected.Records.List) != 3 {
		t.Fatalf("all-scope lookup total = %+v", intersected.Records)
	}
	for _, row := range intersected.Records.List {
		if _, leaked := row["secret"]; leaked {
			t.Fatalf("field-policy intersection leaked secret: %+v", row)
		}
	}
	runtimeDetail, err := GetRuntimeDefinitionDetail(
		tx, Actor{UID: identity.ID, DeptID: identity.DeptID}, flowID,
	)
	if err != nil {
		t.Fatal(err)
	}
	relationsJSON, err := json.Marshal(runtimeDetail.Relations)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(relationsJSON), `"secret"`) {
		t.Fatalf("runtime flow metadata leaked restricted relation field: %s", relationsJSON)
	}
	if _, err := PreviewFlowLookupCandidates(
		tx, Actor{UID: other.ID, DeptID: other.DeptID}, flowID, input,
	); !errors.Is(err, ErrNoPermission) {
		t.Fatalf("unauthorized manager lookup error = %v", err)
	}
	for name, invalidUID := range map[string]int64{
		"missing": 999999999999, "disabled": disabled.ID,
	} {
		invalidInput := input
		invalidInput.IdentityUID = invalidUID
		if _, err := PreviewFlowLookupCandidates(
			tx, managerActor, flowID, invalidInput,
		); err == nil || !strings.Contains(err.Error(), "预览身份") {
			t.Fatalf("%s identity lookup error = %v", name, err)
		}
	}

	if err := tx.Model(&model.EntityFieldAcl{}).
		Where(
			"entity_id = ? AND role_id = ? AND field_id = ?",
			target.ID, managerRole, secretField.ID,
		).
		Update("access", entity.FieldAccessHidden).Error; err != nil {
		t.Fatal(err)
	}
	previewFlow, err := CreateDefinition(tx, managerActor, CreateDefinitionInput{
		Name: "预览字段交集", APIName: fmt.Sprintf("preview_design_%d", suffix),
		FormMode: model.FlowFormModeReference, EntityID: target.ID,
		Type: model.FlowKindApproval,
	})
	if err != nil {
		t.Fatal(err)
	}
	previewInput := PreviewInput{
		IdentityUID: identity.ID, Operation: "can_view",
	}
	preview, err := PreviewFlowDesign(
		tx, managerActor, previewFlow.Definition.ID, previewInput,
	)
	if err != nil {
		t.Fatal(err)
	}
	if previewSecretVisible(preview) {
		t.Fatalf("non-super operator field restriction did not cap identity: %+v", preview.Fields)
	}

	if err := tx.Model(&model.User{}).Where("id = ?", manager.ID).
		Update("is_super", true).Error; err != nil {
		t.Fatal(err)
	}
	previewInput.IdentityUID = manager.ID
	preview, err = PreviewFlowDesign(
		tx, managerActor, previewFlow.Definition.ID, previewInput,
	)
	if err != nil {
		t.Fatal(err)
	}
	if previewSecretVisible(preview) {
		t.Fatalf("database super flag overrode non-super token: %+v", preview.Fields)
	}
	preview, err = PreviewFlowDesign(
		tx, Actor{UID: manager.ID, DeptID: manager.DeptID, IsSuper: true},
		previewFlow.Definition.ID, previewInput,
	)
	if err != nil {
		t.Fatal(err)
	}
	if !previewSecretVisible(preview) {
		t.Fatalf("super token flag was not propagated: %+v", preview.Fields)
	}
	previewInput.IdentityUID = disabled.ID
	if _, err := PreviewFlowDesign(
		tx, managerActor, previewFlow.Definition.ID, previewInput,
	); err == nil || !strings.Contains(err.Error(), "预览身份") {
		t.Fatalf("disabled preview identity error = %v", err)
	}
}

func previewSecretVisible(preview *PreviewResult) bool {
	if preview == nil {
		return false
	}
	for _, field := range preview.Fields {
		if field.Field == "secret" && field.Visible {
			return true
		}
	}
	return false
}
