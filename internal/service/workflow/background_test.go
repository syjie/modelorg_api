package workflow

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestExpectedWritebackEvents(t *testing.T) {
	cases := []struct {
		name   string
		status int
		want   []string
	}{
		{name: "draft skipped", status: model.FlowInstanceStatusDraft, want: nil},
		{name: "running submit", status: model.FlowInstanceStatusRunning, want: []string{model.FlowWritebackSubmit}},
		{name: "approved submit approve", status: model.FlowInstanceStatusApproved, want: []string{model.FlowWritebackSubmit, model.FlowWritebackApprove}},
		{name: "rejected submit reject", status: model.FlowInstanceStatusRejected, want: []string{model.FlowWritebackSubmit, model.FlowWritebackReject}},
		{name: "closed submit close", status: model.FlowInstanceStatusClosed, want: []string{model.FlowWritebackSubmit, model.FlowWritebackClose}},
		{name: "unknown status skipped", status: 99, want: nil},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got := expectedWritebackEvents(tt.status)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("expectedWritebackEvents(%d) = %v, want %v", tt.status, got, tt.want)
			}
		})
	}
}

func TestShouldNotifyTimeout(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	past := now.Add(-time.Minute)
	future := now.Add(time.Minute)
	cases := []struct {
		name string
		task model.FlowTask
		inst model.FlowInstance
		want bool
	}{
		{
			name: "overdue pending current task",
			task: model.FlowTask{Status: model.FlowTaskStatusPending, IsCurrent: true, DueTime: &past},
			inst: model.FlowInstance{Status: model.FlowInstanceStatusRunning},
			want: true,
		},
		{
			name: "due exactly now is not overdue",
			task: model.FlowTask{Status: model.FlowTaskStatusPending, IsCurrent: true, DueTime: &now},
			inst: model.FlowInstance{Status: model.FlowInstanceStatusRunning},
			want: false,
		},
		{
			name: "due in future",
			task: model.FlowTask{Status: model.FlowTaskStatusPending, IsCurrent: true, DueTime: &future},
			inst: model.FlowInstance{Status: model.FlowInstanceStatusRunning},
			want: false,
		},
		{
			name: "no due time",
			task: model.FlowTask{Status: model.FlowTaskStatusPending, IsCurrent: true},
			inst: model.FlowInstance{Status: model.FlowInstanceStatusRunning},
			want: false,
		},
		{
			name: "already notified",
			task: model.FlowTask{Status: model.FlowTaskStatusPending, IsCurrent: true, DueTime: &past, TimeoutNotified: true},
			inst: model.FlowInstance{Status: model.FlowInstanceStatusRunning},
			want: false,
		},
		{
			name: "not current task",
			task: model.FlowTask{Status: model.FlowTaskStatusPending, IsCurrent: false, DueTime: &past},
			inst: model.FlowInstance{Status: model.FlowInstanceStatusRunning},
			want: false,
		},
		{
			name: "task already handled",
			task: model.FlowTask{Status: model.FlowTaskStatusApproved, IsCurrent: true, DueTime: &past},
			inst: model.FlowInstance{Status: model.FlowInstanceStatusRunning},
			want: false,
		},
		{
			name: "instance not running",
			task: model.FlowTask{Status: model.FlowTaskStatusPending, IsCurrent: true, DueTime: &past},
			inst: model.FlowInstance{Status: model.FlowInstanceStatusApproved},
			want: false,
		},
		{
			name: "nil due time guard",
			task: model.FlowTask{Status: model.FlowTaskStatusPending, IsCurrent: true, DueTime: nil},
			inst: model.FlowInstance{Status: model.FlowInstanceStatusRunning},
			want: false,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldNotifyTimeout(&tt.task, &tt.inst, now); got != tt.want {
				t.Fatalf("shouldNotifyTimeout = %v, want %v", got, tt.want)
			}
		})
	}
	if shouldNotifyTimeout(nil, &model.FlowInstance{Status: model.FlowInstanceStatusRunning}, now) {
		t.Fatal("nil task must not notify")
	}
	if shouldNotifyTimeout(&model.FlowTask{Status: model.FlowTaskStatusPending, IsCurrent: true, DueTime: &past}, nil, now) {
		t.Fatal("nil instance must not notify")
	}
}

func TestNormalizeBackgroundInterval(t *testing.T) {
	if got := normalizeBackgroundInterval(0); got != 60*time.Second {
		t.Fatalf("interval 0 = %v, want 60s", got)
	}
	if got := normalizeBackgroundInterval(-time.Second); got != 60*time.Second {
		t.Fatalf("negative interval = %v, want 60s", got)
	}
	if got := normalizeBackgroundInterval(5 * time.Second); got != 5*time.Second {
		t.Fatalf("interval 5s = %v, want 5s", got)
	}
}

func TestBackgroundNilDB(t *testing.T) {
	if _, err := ScanTimeoutTasks(nil, time.Now()); err == nil {
		t.Fatal("ScanTimeoutTasks(nil) should return an error")
	}
	if _, err := ReconcileWritebacks(nil); err == nil {
		t.Fatal("ReconcileWritebacks(nil) should return an error")
	}
}

func TestFlowWorkerAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_DB_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	rollback := errors.New("rollback test transaction")
	err = db.Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		due := now.Add(-time.Hour)
		inst := model.FlowInstance{
			FlowID:         990001,
			Title:          "超时测试实例",
			Status:         model.FlowInstanceStatusRunning,
			CurrentNodeKey: "approval",
			ApplicantUID:   990001,
			Version:        1,
		}
		if err := tx.Create(&inst).Error; err != nil {
			return err
		}
		task := model.FlowTask{
			InstanceID:  inst.ID,
			NodeKey:     "approval",
			NodeName:    "部门审批",
			AssigneeUID: 990002,
			Status:      model.FlowTaskStatusPending,
			IsCurrent:   true,
			DueTime:     &due,
			Version:     1,
		}
		if err := tx.Create(&task).Error; err != nil {
			return err
		}
		notified, err := ScanTimeoutTasks(tx, now)
		if err != nil {
			return err
		}
		if notified != 1 {
			t.Fatalf("first scan notified = %d, want 1", notified)
		}
		var gotTask model.FlowTask
		if err := tx.First(&gotTask, task.ID).Error; err != nil {
			return err
		}
		if !gotTask.TimeoutNotified {
			t.Fatal("task timeout_notified = false, want true")
		}
		var logs []model.FlowLog
		if err := tx.Where("instance_id = ? AND action = ?", inst.ID, "timeout").Find(&logs).Error; err != nil {
			return err
		}
		if len(logs) != 1 || logs[0].UID != 0 || logs[0].NodeKey != "approval" ||
			logs[0].Content != "任务「部门审批」已超时" {
			t.Fatalf("timeout logs = %+v", logs)
		}
		var msgs []model.Message
		if err := tx.Where("receiver_uid = ? AND biz_type = ? AND biz_id = ?",
			990002, "flow_instance", inst.ID).Find(&msgs).Error; err != nil {
			return err
		}
		if len(msgs) != 1 || msgs[0].Type != model.MessageTypeTodo ||
			msgs[0].Title != "审批任务已超时" ||
			strings.Contains(msgs[0].Content, "超时测试实例") {
			t.Fatalf("timeout messages = %+v", msgs)
		}
		var audits []model.SystemLog
		if err := tx.Where("table_name = ? AND pk_id = ? AND field = ?",
			model.FlowTask{}.TableName(), task.ID, "timeout_notified").Find(&audits).Error; err != nil {
			return err
		}
		if len(audits) != 1 || audits[0].OldValue != "false" || audits[0].NewValue != "true" {
			t.Fatalf("timeout audits = %+v", audits)
		}
		again, err := ScanTimeoutTasks(tx, now)
		if err != nil {
			return err
		}
		if again != 0 {
			t.Fatalf("second scan notified = %d, want 0", again)
		}

		statuses := []int{
			model.FlowInstanceStatusDraft,
			model.FlowInstanceStatusRunning,
			model.FlowInstanceStatusApproved,
			model.FlowInstanceStatusRejected,
			model.FlowInstanceStatusClosed,
		}
		created := make([]model.FlowInstance, 0, len(statuses))
		for i, status := range statuses {
			row := model.FlowInstance{
				FlowID:         990002,
				EntityID:       int64(100 + i),
				RecordID:       int64(200 + i),
				Title:          "对账测试",
				Status:         status,
				ApplicantUID:   990001,
				Version:        2,
				CurrentNodeKey: "end",
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			created = append(created, row)
		}
		repaired, err := ReconcileWritebacks(tx)
		if err != nil {
			return err
		}
		if repaired != 8 {
			t.Fatalf("reconcile repaired = %d, want 8", repaired)
		}
		repairedAgain, err := ReconcileWritebacks(tx)
		if err != nil {
			return err
		}
		if repairedAgain != 0 {
			t.Fatalf("second reconcile repaired = %d, want 0", repairedAgain)
		}
		var closedWbs []model.FlowWriteback
		closedID := created[len(created)-1].ID
		if err := tx.Where("instance_id = ?", closedID).Order("id asc").Find(&closedWbs).Error; err != nil {
			return err
		}
		if len(closedWbs) != 2 ||
			closedWbs[0].Event != model.FlowWritebackSubmit ||
			closedWbs[1].Event != model.FlowWritebackClose ||
			closedWbs[0].Version != 2 || closedWbs[1].Status != model.FlowInstanceStatusClosed {
			t.Fatalf("closed writebacks = %+v", closedWbs)
		}
		var draftWbs int64
		if err := tx.Model(&model.FlowWriteback{}).Where("instance_id = ?", created[0].ID).Count(&draftWbs).Error; err != nil {
			return err
		}
		if draftWbs != 0 {
			t.Fatalf("draft writebacks = %d, want 0", draftWbs)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("integration test failed: %v", err)
	}
}
