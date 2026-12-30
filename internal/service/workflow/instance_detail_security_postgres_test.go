package workflow

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

func createInstanceDetailTestUser(
	t *testing.T,
	db *gorm.DB,
	label string,
) model.User {
	t.Helper()
	user := model.User{
		Username: fmt.Sprintf("instance_%s_%d", label, time.Now().UnixNano()),
		Nickname: "实例详情测试用户",
		Status:   model.UserStatusEnabled,
	}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create %s user: %v", label, err)
	}
	return user
}

func TestInstanceDetailHidesUnauthorizedTargetRecordAgainstPostgres(t *testing.T) {
	db, _ := openIsolatedAdvancedFlowTestDB(t)
	admin, _ := createAdvancedRegressionActor(t, db, "instance_detail")
	adminActor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
	applicant := createInstanceDetailTestUser(t, db, "applicant")
	owner := createInstanceDetailTestUser(t, db, "owner")

	flow, err := CreateDefinition(db, adminActor, CreateDefinitionInput{
		Name: "目标记录权限", FormMode: model.FlowFormModeSelf,
		Fields: []entity.FieldInput{{Field: "memo", Label: "说明", Type: "input"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	flowID := flow.Definition.ID
	if _, err := SaveDefinitionDesign(db, adminActor, flowID, SaveDefinitionDesignInput{
		FlowJSON: JSONList{
			{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"approve"}},
			advancedApprovalNode("approve", "审批", "end", admin),
			{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := PublishDefinition(db, adminActor, flowID); err != nil {
		t.Fatal(err)
	}
	applicantActor := Actor{UID: applicant.ID, DeptID: applicant.DeptID}
	created, err := CreateInstance(db, adminActor, flowID, CreateInstanceInput{
		Data: map[string]any{"memo": "申请内容"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.FlowInstance{}).Where("id = ?", created.Instance.ID).
		Update("applicant_uid", applicant.ID).Error; err != nil {
		t.Fatal(err)
	}

	target, err := entity.CreateEntity(db, admin.ID, entity.CreateInput{
		Name: "私有目标", APIName: fmt.Sprintf("private_target_%d", time.Now().UnixNano()),
		AclMode: model.AclModePrivate,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entity.AddField(db, nil, admin.ID, target.ID, entity.FieldInput{
		Field: "secret", Label: "机密", Type: "input",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := entity.PublishEntity(db, db, admin.ID, target.ID, false); err != nil {
		t.Fatal(err)
	}
	targetDetail, err := entity.GetEntity(db, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	ownerActor := Actor{UID: owner.ID, DeptID: owner.DeptID}
	targetRecordID, err := entity.CreateRecord(
		db, targetDetail.Entity, targetDetail.Fields,
		ownerActor.UID, ownerActor.DeptID, false, map[string]any{"secret": "不能泄露"},
	)
	if err != nil {
		t.Fatal(err)
	}
	execution := model.FlowNodeExecution{
		InstanceID: created.Instance.ID, NodeKey: "update", NodeType: "update",
		Status: "failed", TargetEntityID: target.ID, TargetRecordID: targetRecordID,
		ResultSummary:      fmt.Sprintf("已更新记录 #%d 的机密内容", targetRecordID),
		ErrorSummary:       fmt.Sprintf("记录 #%d 写入失败：secret=不能泄露", targetRecordID),
		ReconciliationNote: fmt.Sprintf("已按记录 #%d 对账", targetRecordID),
		IdempotencyKey:     fmt.Sprintf("instance-detail-%d", time.Now().UnixNano()),
	}
	if err := db.Create(&execution).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.FlowCc{
		InstanceID: created.Instance.ID, NodeKey: "copy", UID: owner.ID,
	}).Error; err != nil {
		t.Fatal(err)
	}

	hidden, err := GetInstanceDetail(db, applicantActor, created.Instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(hidden.NodeExecutions) != 1 {
		t.Fatalf("node execution count = %d", len(hidden.NodeExecutions))
	}
	gotHidden := hidden.NodeExecutions[0]
	if gotHidden.TargetEntityID != 0 || gotHidden.TargetRecordID != 0 ||
		gotHidden.ResultSummary == execution.ResultSummary ||
		gotHidden.ErrorSummary == execution.ErrorSummary ||
		gotHidden.ReconciliationNote == execution.ReconciliationNote {
		t.Fatalf("target record was not redacted: %+v", gotHidden)
	}
	secretRecordID := strconv.FormatInt(targetRecordID, 10)
	for label, value := range map[string]string{
		"结果": gotHidden.ResultSummary,
		"错误": gotHidden.ErrorSummary,
		"对账": gotHidden.ReconciliationNote,
	} {
		if strings.Contains(value, secretRecordID) || strings.Contains(value, "不能泄露") {
			t.Fatalf("%s leaked target record data: %q", label, value)
		}
	}

	for label, actor := range map[string]Actor{
		"目标记录所有者": ownerActor,
		"超管":      adminActor,
	} {
		visible, viewErr := GetInstanceDetail(db, actor, created.Instance.ID)
		if viewErr != nil {
			t.Fatalf("%s view detail: %v", label, viewErr)
		}
		if len(visible.NodeExecutions) != 1 {
			t.Fatalf("%s node execution count = %d", label, len(visible.NodeExecutions))
		}
		got := visible.NodeExecutions[0]
		if got.TargetEntityID != target.ID || got.TargetRecordID != targetRecordID ||
			got.ResultSummary != execution.ResultSummary ||
			got.ErrorSummary != execution.ErrorSummary ||
			got.ReconciliationNote != execution.ReconciliationNote {
			t.Fatalf("%s unexpected execution: %+v", label, got)
		}
	}
}
