package workflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"modelorg-api/internal/database"
	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/service/entity"
)

func openIsolatedAdvancedFlowTestDB(
	t *testing.T,
) (*gorm.DB, string) {
	t.Helper()
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_DB_DSN not set")
	}
	adminDB, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open isolated schema admin database: %v", err)
	}
	schema := fmt.Sprintf("flow_d18c_%d", time.Now().UnixNano())
	if err := adminDB.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatalf("create isolated schema: %v", err)
	}
	t.Cleanup(func() {
		_ = adminDB.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE").Error
		if sqlDB, sqlErr := adminDB.DB(); sqlErr == nil {
			_ = sqlDB.Close()
		}
	})
	isolatedDSN := dsn + " search_path=" + schema + ",public"
	db, err := gorm.Open(postgres.Open(isolatedDSN), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open isolated flow database: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, sqlErr := db.DB(); sqlErr == nil {
			_ = sqlDB.Close()
		}
	})
	if err := database.Migrate(db); err != nil {
		t.Fatalf("migrate isolated flow database: %v", err)
	}
	return db, isolatedDSN
}

func openAdvancedRegressionDB(t *testing.T, dsn string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open flow regression database: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, sqlErr := db.DB(); sqlErr == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func createAdvancedRegressionActor(
	t *testing.T,
	db *gorm.DB,
	label string,
) (model.User, Actor) {
	t.Helper()
	admin := model.User{
		Username: fmt.Sprintf("d18c_%s_%d", label, time.Now().UnixNano()),
		Nickname: "D18-C 验收管理员",
		Status:   model.UserStatusEnabled,
		IsSuper:  true,
	}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatalf("create D18-C admin: %v", err)
	}
	return admin, Actor{
		UID: admin.ID, DeptID: admin.DeptID, IsSuper: true,
	}
}

func publishAdvancedDelayRegressionFlow(
	t *testing.T,
	db *gorm.DB,
	admin model.User,
	entityID int64,
	name string,
) (int64, int64) {
	t.Helper()
	flowID, _, err := publishAdvancedTestFlow(
		db, admin, name, fmt.Sprintf("d18c_delay_%d", time.Now().UnixNano()),
		entityID,
		JSONList{
			{
				"nodeId": "start", "nodeType": FlowNodeTypeNumStart,
				"nodeTo": []string{"delay"},
			},
			{
				"nodeId": "delay", "nodeType": FlowNodeTypeNumDelay,
				"nodeTo": []string{"approve"},
				"nodeProperty": map[string]any{"delayConfig": map[string]any{
					"timingMode": "duration", "durationSeconds": 10,
				}},
			},
			advancedApprovalNode("approve", "到期审批", "end", admin),
			{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
		},
	)
	if err != nil {
		t.Fatalf("publish delay flow: %v", err)
	}
	return flowID, 0
}

func TestDelayWorkerRecoversAfterReconnectAndConcurrentScansAdvanceOnce(
	t *testing.T,
) {
	db, dsn := openIsolatedAdvancedFlowTestDB(t)
	admin, actor := createAdvancedRegressionActor(t, db, "restart")
	detail, err := createAdvancedTestEntity(
		db, admin, "D18-C 重启实体",
		fmt.Sprintf("d18c_restart_entity_%d", time.Now().UnixNano()),
		[]entity.FieldInput{{Field: "memo", Type: "input", Label: "说明", Sort: 1}},
	)
	if err != nil {
		t.Fatalf("create D18-C restart entity: %v", err)
	}
	flowID, _ := publishAdvancedDelayRegressionFlow(
		t, db, admin, detail.Entity.ID, "D18-C 重启恢复",
	)
	t0 := time.Now().In(apptime.Location).Truncate(time.Millisecond)
	instance, err := CreateInstance(
		apptime.WithDB(db, t0), actor, flowID,
		CreateInstanceInput{Data: map[string]any{"memo": "restart"}},
	)
	if err != nil {
		t.Fatalf("create restart instance: %v", err)
	}
	var execution model.FlowNodeExecution
	if err := db.Where(
		"instance_id = ? AND node_type = ?",
		instance.Instance.ID, model.FlowNodeTypeDelay,
	).First(&execution).Error; err != nil {
		t.Fatalf("load restart delay execution: %v", err)
	}
	if execution.DueAt == nil {
		t.Fatalf("restart delay has no due time: %+v", execution)
	}
	if sqlDB, sqlErr := db.DB(); sqlErr == nil {
		_ = sqlDB.Close()
	}
	restarted := openAdvancedRegressionDB(t, dsn)
	due := execution.DueAt.Add(time.Second)
	processed, err := ProcessFlowNodeExecutions(
		apptime.WithDB(restarted, due), due, 100,
	)
	if err != nil || processed != 1 {
		t.Fatalf("restarted worker processed=%d err=%v", processed, err)
	}
	if err := restarted.First(&execution, execution.ID).Error; err != nil {
		t.Fatalf("reload restart execution: %v", err)
	}
	if execution.Status != model.FlowNodeExecutionStatusCompleted {
		t.Fatalf("restarted delay status = %s", execution.Status)
	}
	var restartTasks int64
	if err := restarted.Model(&model.FlowTask{}).
		Where("instance_id = ? AND node_key = ?", instance.Instance.ID, "approve").
		Count(&restartTasks).Error; err != nil {
		t.Fatalf("count restart approval tasks: %v", err)
	}
	if restartTasks != 1 {
		t.Fatalf("restart approval tasks = %d, want 1", restartTasks)
	}

	concurrentInstance, err := CreateInstance(
		apptime.WithDB(restarted, t0), actor, flowID,
		CreateInstanceInput{Data: map[string]any{"memo": "concurrent"}},
	)
	if err != nil {
		t.Fatalf("create concurrent delay instance: %v", err)
	}
	var concurrentExecution model.FlowNodeExecution
	if err := restarted.Where(
		"instance_id = ? AND node_type = ?",
		concurrentInstance.Instance.ID, model.FlowNodeTypeDelay,
	).First(&concurrentExecution).Error; err != nil {
		t.Fatalf("load concurrent delay execution: %v", err)
	}
	workerA := openAdvancedRegressionDB(t, dsn)
	workerB := openAdvancedRegressionDB(t, dsn)
	concurrentDue := concurrentExecution.DueAt.Add(time.Second)
	start := make(chan struct{})
	results := make(chan struct {
		count int
		err   error
	}, 2)
	for _, worker := range []*gorm.DB{workerA, workerB} {
		go func(workerDB *gorm.DB) {
			<-start
			count, processErr := ProcessFlowNodeExecutions(
				apptime.WithDB(workerDB, concurrentDue),
				concurrentDue, 100,
			)
			results <- struct {
				count int
				err   error
			}{count: count, err: processErr}
		}(worker)
	}
	close(start)
	totalProcessed := 0
	for range 2 {
		select {
		case result := <-results:
			if result.err != nil {
				t.Fatalf("concurrent worker: %v", result.err)
			}
			totalProcessed += result.count
		case <-time.After(10 * time.Second):
			t.Fatal("concurrent workers did not finish")
		}
	}
	if totalProcessed != 1 {
		t.Fatalf("concurrent workers processed=%d, want 1", totalProcessed)
	}
	var concurrentTasks int64
	if err := restarted.Model(&model.FlowTask{}).
		Where(
			"instance_id = ? AND node_key = ?",
			concurrentInstance.Instance.ID, "approve",
		).Count(&concurrentTasks).Error; err != nil {
		t.Fatalf("count concurrent approval tasks: %v", err)
	}
	if concurrentTasks != 1 {
		t.Fatalf("concurrent approval tasks = %d, want 1", concurrentTasks)
	}
}

func TestWorkerAndParentWithdrawUseAncestorFirstLocksWithoutDeadlock(
	t *testing.T,
) {
	db, dsn := openIsolatedAdvancedFlowTestDB(t)
	admin, actor := createAdvancedRegressionActor(t, db, "lock")
	detail, err := createAdvancedTestEntity(
		db, admin, "D18-C 锁顺序实体",
		fmt.Sprintf("d18c_lock_entity_%d", time.Now().UnixNano()),
		[]entity.FieldInput{{Field: "memo", Type: "input", Label: "说明", Sort: 1}},
	)
	if err != nil {
		t.Fatalf("create lock entity: %v", err)
	}
	childFlowID, childVersionID, err := publishAdvancedTestFlow(
		db, admin, "D18-C 锁顺序子流程",
		fmt.Sprintf("d18c_lock_child_%d", time.Now().UnixNano()),
		detail.Entity.ID,
		JSONList{
			{
				"nodeId": "start", "nodeType": FlowNodeTypeNumStart,
				"nodeTo": []string{"delay"},
			},
			{
				"nodeId": "delay", "nodeType": FlowNodeTypeNumDelay,
				"nodeTo": []string{"approve"},
				"nodeProperty": map[string]any{"delayConfig": map[string]any{
					"timingMode": "duration", "durationSeconds": 10,
				}},
			},
			advancedApprovalNode("approve", "子流程到期审批", "end", admin),
			{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
		},
	)
	if err != nil {
		t.Fatalf("publish lock child flow: %v", err)
	}
	parentFlowID, _, err := publishAdvancedTestFlow(
		db, admin, "D18-C 锁顺序父流程",
		fmt.Sprintf("d18c_lock_parent_%d", time.Now().UnixNano()),
		detail.Entity.ID,
		JSONList{
			{
				"nodeId": "start", "nodeType": FlowNodeTypeNumStart,
				"nodeTo": []string{"subflow"},
			},
			{
				"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
				"nodeTo": []string{"after"},
				"nodeProperty": map[string]any{"subflowConfig": map[string]any{
					"flowId": childFlowID, "flowVersionId": childVersionID,
				}},
			},
			advancedApprovalNode("after", "父流程后续审批", "end", admin),
			{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
		},
	)
	if err != nil {
		t.Fatalf("publish lock parent flow: %v", err)
	}
	t0 := time.Now().In(apptime.Location).Truncate(time.Millisecond)
	parent, err := CreateInstance(
		apptime.WithDB(db, t0), actor, parentFlowID,
		CreateInstanceInput{Data: map[string]any{"memo": "lock order"}},
	)
	if err != nil {
		t.Fatalf("create lock parent instance: %v", err)
	}
	var child model.FlowInstance
	if err := db.Where(
		"parent_instance_id = ?", parent.Instance.ID,
	).First(&child).Error; err != nil {
		t.Fatalf("load lock child instance: %v", err)
	}
	var delayExecution model.FlowNodeExecution
	if err := db.Where(
		"instance_id = ? AND node_type = ?",
		child.ID, model.FlowNodeTypeDelay,
	).First(&delayExecution).Error; err != nil {
		t.Fatalf("load lock child delay execution: %v", err)
	}
	if delayExecution.DueAt == nil {
		t.Fatalf("lock child delay has no due time: %+v", delayExecution)
	}
	workerDB := openAdvancedRegressionDB(t, dsn)
	withdrawDB := openAdvancedRegressionDB(t, dsn)
	blockerDB := openAdvancedRegressionDB(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	blocked := make(chan struct{})
	release := make(chan struct{})
	blockerDone := make(chan error, 1)
	go func() {
		blockerDone <- blockerDB.WithContext(ctx).Transaction(
			func(tx *gorm.DB) error {
				var row struct{ ID int64 }
				if err := tx.Clauses(lockForUpdate()).
					Table(model.FlowInstance{}.TableName()).
					Select("id").Where("id = ?", child.ID).
					Take(&row).Error; err != nil {
					return err
				}
				close(blocked)
				<-release
				return nil
			},
		)
	}()
	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal("child lock blocker did not start")
	}
	due := delayExecution.DueAt.Add(time.Second)
	workerDone := make(chan error, 1)
	go func() {
		count, processErr := ProcessFlowNodeExecutions(
			apptime.WithDB(workerDB.WithContext(ctx), due), due, 100,
		)
		if processErr == nil && count != 1 {
			processErr = fmt.Errorf("worker processed=%d, want 1", count)
		}
		workerDone <- processErr
	}()
	select {
	case err := <-workerDone:
		close(release)
		t.Fatalf("worker returned before child lock was released: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	withdrawDone := make(chan error, 1)
	go func() {
		_, withdrawErr := WithdrawInstance(
			withdrawDB.WithContext(ctx), actor, parent.Instance.ID,
			WithdrawInput{Comment: "并发撤回父流程"},
		)
		withdrawDone <- withdrawErr
	}()
	select {
	case err := <-withdrawDone:
		close(release)
		t.Fatalf("parent withdraw returned before worker released ancestor lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	for label, result := range map[string]<-chan error{
		"blocker":  blockerDone,
		"worker":   workerDone,
		"withdraw": withdrawDone,
	} {
		select {
		case err := <-result:
			if err != nil {
				t.Fatalf("%s failed: %v", label, err)
			}
		case <-ctx.Done():
			t.Fatalf("%s deadlocked: %v", label, ctx.Err())
		}
	}
	var savedParent, savedChild model.FlowInstance
	if err := db.First(&savedParent, parent.Instance.ID).Error; err != nil {
		t.Fatalf("reload closed parent: %v", err)
	}
	if err := db.First(&savedChild, child.ID).Error; err != nil {
		t.Fatalf("reload closed child: %v", err)
	}
	if savedParent.Status != model.FlowInstanceStatusClosed ||
		savedChild.Status != model.FlowInstanceStatusClosed {
		t.Fatalf(
			"concurrent close statuses parent=%d child=%d",
			savedParent.Status, savedChild.Status,
		)
	}
	var pendingChildTasks int64
	if err := db.Model(&model.FlowTask{}).
		Where("instance_id = ? AND status = ?", child.ID, model.FlowTaskStatusPending).
		Count(&pendingChildTasks).Error; err != nil {
		t.Fatalf("count child pending tasks: %v", err)
	}
	if pendingChildTasks != 0 {
		t.Fatalf("closed child retains %d pending tasks", pendingChildTasks)
	}
}

func TestTimeoutWorkerAndParentWithdrawUseAncestorFirstLocksWithoutDeadlock(
	t *testing.T,
) {
	db, dsn := openIsolatedAdvancedFlowTestDB(t)
	admin, actor := createAdvancedRegressionActor(t, db, "timeout_lock")
	detail, err := createAdvancedTestEntity(
		db, admin, "D18-C 超时锁实体",
		fmt.Sprintf("d18c_timeout_lock_entity_%d", time.Now().UnixNano()),
		[]entity.FieldInput{{Field: "memo", Type: "input", Label: "说明", Sort: 1}},
	)
	if err != nil {
		t.Fatalf("create timeout lock entity: %v", err)
	}
	childFlowID, childVersionID, err := publishAdvancedTestFlow(
		db, admin, "D18-C 超时锁子流程",
		fmt.Sprintf("d18c_timeout_lock_child_%d", time.Now().UnixNano()),
		detail.Entity.ID,
		JSONList{
			{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"approve"}},
			advancedApprovalNode("approve", "超时锁子审批", "end", admin),
			{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
		},
	)
	if err != nil {
		t.Fatalf("publish timeout lock child flow: %v", err)
	}
	parentFlowID, _, err := publishAdvancedTestFlow(
		db, admin, "D18-C 超时锁父流程",
		fmt.Sprintf("d18c_timeout_lock_parent_%d", time.Now().UnixNano()),
		detail.Entity.ID,
		JSONList{
			{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"subflow"}},
			{
				"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
				"nodeTo": []string{"after"},
				"nodeProperty": map[string]any{"subflowConfig": map[string]any{
					"flowId": childFlowID, "flowVersionId": childVersionID,
				}},
			},
			advancedApprovalNode("after", "超时锁父后续审批", "end", admin),
			{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
		},
	)
	if err != nil {
		t.Fatalf("publish timeout lock parent flow: %v", err)
	}
	t0 := time.Now().In(apptime.Location).Truncate(time.Millisecond)
	parent, err := CreateInstance(
		apptime.WithDB(db, t0), actor, parentFlowID,
		CreateInstanceInput{Data: map[string]any{"memo": "timeout lock"}},
	)
	if err != nil {
		t.Fatalf("create timeout lock parent: %v", err)
	}
	var child model.FlowInstance
	if err := db.Where(
		"parent_instance_id = ?", parent.Instance.ID,
	).First(&child).Error; err != nil {
		t.Fatalf("load timeout lock child: %v", err)
	}
	var task model.FlowTask
	if err := db.Where(
		"instance_id = ? AND status = ?", child.ID, model.FlowTaskStatusPending,
	).First(&task).Error; err != nil {
		t.Fatalf("load timeout lock task: %v", err)
	}
	due := t0.Add(-time.Second)
	if err := db.Model(&model.FlowTask{}).
		Where("id = ?", task.ID).Update("due_time", due).Error; err != nil {
		t.Fatalf("set timeout lock due time: %v", err)
	}
	scanDB := openAdvancedRegressionDB(t, dsn)
	withdrawDB := openAdvancedRegressionDB(t, dsn)
	blockerDB := openAdvancedRegressionDB(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	blocked := make(chan struct{})
	release := make(chan struct{})
	blockerDone := make(chan error, 1)
	go func() {
		blockerDone <- blockerDB.WithContext(ctx).Transaction(
			func(tx *gorm.DB) error {
				var row struct{ ID int64 }
				if err := tx.Clauses(lockForUpdate()).
					Table(model.FlowInstance{}.TableName()).
					Select("id").Where("id = ?", child.ID).
					Take(&row).Error; err != nil {
					return err
				}
				close(blocked)
				<-release
				return nil
			},
		)
	}()
	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal("timeout child blocker did not start")
	}
	scanNow := t0.Add(2 * time.Second)
	scanDone := make(chan struct {
		count int
		err   error
	}, 1)
	go func() {
		count, scanErr := ScanTimeoutTasks(
			scanDB.WithContext(ctx), scanNow,
		)
		scanDone <- struct {
			count int
			err   error
		}{count: count, err: scanErr}
	}()
	select {
	case result := <-scanDone:
		close(release)
		t.Fatalf("timeout worker returned before child lock release: %+v", result)
	case <-time.After(150 * time.Millisecond):
	}
	withdrawDone := make(chan error, 1)
	go func() {
		_, withdrawErr := WithdrawInstance(
			withdrawDB.WithContext(ctx), actor, parent.Instance.ID,
			WithdrawInput{Comment: "超时并撤回"},
		)
		withdrawDone <- withdrawErr
	}()
	select {
	case err := <-withdrawDone:
		close(release)
		t.Fatalf("withdraw returned before timeout worker release: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-blockerDone:
		if err != nil {
			t.Fatalf("timeout lock blocker: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("timeout lock blocker deadlocked")
	}
	select {
	case result := <-scanDone:
		if result.err != nil || result.count != 1 {
			t.Fatalf(
				"timeout worker count=%d err=%v", result.count, result.err,
			)
		}
	case <-ctx.Done():
		t.Fatal("timeout worker deadlocked")
	}
	select {
	case err := <-withdrawDone:
		if err != nil {
			t.Fatalf("concurrent timeout withdraw: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("timeout withdraw deadlocked")
	}
	var savedParent, savedChild model.FlowInstance
	if err := db.First(&savedParent, parent.Instance.ID).Error; err != nil {
		t.Fatalf("reload timeout parent: %v", err)
	}
	if err := db.First(&savedChild, child.ID).Error; err != nil {
		t.Fatalf("reload timeout child: %v", err)
	}
	if savedParent.Status != model.FlowInstanceStatusClosed ||
		savedChild.Status != model.FlowInstanceStatusClosed {
		t.Fatalf(
			"timeout withdraw statuses parent=%d child=%d",
			savedParent.Status, savedChild.Status,
		)
	}
	if err := db.First(&task, task.ID).Error; err != nil {
		t.Fatalf("reload timeout task: %v", err)
	}
	if !task.TimeoutNotified ||
		task.Status != model.FlowTaskStatusCanceled {
		t.Fatalf("timeout/withdraw task = %+v", task)
	}
}

func TestSubflowInputMissingPoliciesUseRealCreationAgainstPostgres(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback subflow input policy test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("d18c_input_admin_%d", suffix),
			Nickname: "输入策略管理员", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		childEntity, err := createAdvancedTestEntity(
			tx, admin, "输入策略子实体", fmt.Sprintf("d18c_input_child_%d", suffix),
			[]entity.FieldInput{{Field: "memo", Type: "input", Label: "输入说明", Sort: 1}},
		)
		if err != nil {
			return err
		}
		childFlowID, childVersionID, err := publishAdvancedTestFlow(
			tx, admin, "输入策略子流程", fmt.Sprintf("d18c_input_child_flow_%d", suffix),
			childEntity.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"approve"}},
				advancedApprovalNode("approve", "输入子审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		parentEntity, err := createAdvancedTestEntity(
			tx, admin, "输入策略父实体", fmt.Sprintf("d18c_input_parent_%d", suffix),
			[]entity.FieldInput{{Field: "seed", Type: "input", Label: "可选种子", Sort: 1}},
		)
		if err != nil {
			return err
		}
		for index, policy := range []string{"error", "default", "skip"} {
			mapping := map[string]any{
				"target":  "memo",
				"source":  map[string]any{"kind": "field", "field": "seed"},
				"missing": policy,
			}
			if policy == "default" {
				mapping["default"] = "缺省输入"
			}
			parentFlowID, _, err := publishAdvancedTestFlow(
				tx, admin, "输入策略-"+policy,
				fmt.Sprintf("d18c_input_parent_flow_%d_%d", suffix, index),
				parentEntity.Entity.ID,
				JSONList{
					{
						"nodeId": "start", "nodeType": FlowNodeTypeNumStart,
						"nodeTo": []string{"subflow"},
					},
					{
						"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
						"nodeTo": []string{"after"},
						"nodeProperty": map[string]any{"subflowConfig": map[string]any{
							"flowId": childFlowID, "flowVersionId": childVersionID,
							"inputMapping": []any{mapping},
						}},
					},
					advancedApprovalNode("after", "输入后审批", "end", admin),
					{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
				},
			)
			if err != nil {
				return err
			}
			parent, err := CreateInstance(
				tx, actor, parentFlowID, CreateInstanceInput{Data: map[string]any{}},
			)
			if err != nil {
				return err
			}
			var children []model.FlowInstance
			if err := tx.Where(
				"parent_instance_id = ?", parent.Instance.ID,
			).Find(&children).Error; err != nil {
				return err
			}
			if policy == "error" {
				var saved model.FlowInstance
				if err := tx.First(&saved, parent.Instance.ID).Error; err != nil {
					return err
				}
				if len(children) != 0 || !saved.Paused ||
					!strings.Contains(saved.PauseReason, "缺值") {
					return fmt.Errorf(
						"error policy children=%d parent=%+v", len(children), saved,
					)
				}
				continue
			}
			if len(children) != 1 {
				return fmt.Errorf("%s policy created %d children", policy, len(children))
			}
			record, err := entity.GetRecordForAutomation(
				tx, childEntity.Entity, childEntity.Fields, children[0].RecordID,
				admin.ID, admin.DeptID, true,
			)
			if err != nil {
				return err
			}
			if policy == "default" && record["memo"] != "缺省输入" {
				return fmt.Errorf("default policy child record = %+v", record)
			}
			if policy == "skip" && !entity.AutomationValueEmpty(record["memo"]) {
				return fmt.Errorf("skip policy child record = %+v", record)
			}
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("subflow input policy test: %v", err)
	}
}

func TestPausedParentWithdrawAndCloseClearAndAuditPauseStateAgainstPostgres(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback paused parent termination test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("d18c_paused_admin_%d", suffix),
			Nickname: "暂停终止管理员", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		detail, err := createAdvancedTestEntity(
			tx, admin, "暂停终止实体",
			fmt.Sprintf("d18c_paused_entity_%d", suffix),
			[]entity.FieldInput{{Field: "memo", Type: "input", Label: "说明", Sort: 1}},
		)
		if err != nil {
			return err
		}
		childFlowID, childVersionID, err := publishAdvancedTestFlow(
			tx, admin, "暂停终止子流程",
			fmt.Sprintf("d18c_paused_child_flow_%d", suffix),
			detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"approve"}},
				advancedApprovalNode("approve", "暂停终止子审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		parentFlowID, _, err := publishAdvancedTestFlow(
			tx, admin, "暂停终止父流程",
			fmt.Sprintf("d18c_paused_parent_flow_%d", suffix),
			detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"subflow"}},
				{
					"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
					"nodeTo": []string{"after"},
					"nodeProperty": map[string]any{"subflowConfig": map[string]any{
						"flowId": childFlowID, "flowVersionId": childVersionID,
					}},
				},
				advancedApprovalNode("after", "暂停终止父后续审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		for index, action := range []string{"withdraw", "close"} {
			parent, err := CreateInstance(
				tx, actor, parentFlowID,
				CreateInstanceInput{Data: map[string]any{"memo": action}},
			)
			if err != nil {
				return err
			}
			var child model.FlowInstance
			if err := tx.Where(
				"parent_instance_id = ?", parent.Instance.ID,
			).First(&child).Error; err != nil {
				return err
			}
			var task model.FlowTask
			if err := tx.Where(
				"instance_id = ? AND status = ?", child.ID, model.FlowTaskStatusPending,
			).First(&task).Error; err != nil {
				return err
			}
			if _, err := RejectTask(
				tx, actor, child.ID, task.ID, RejectInput{Comment: "默认暂停父流程"},
			); err != nil {
				return err
			}
			var rejectedChild model.FlowInstance
			if err := tx.First(&rejectedChild, child.ID).Error; err != nil {
				return err
			}
			if rejectedChild.Status != model.FlowInstanceStatusRejected {
				return fmt.Errorf(
					"%s setup child status = %d", action, rejectedChild.Status,
				)
			}
			var paused model.FlowInstance
			if err := tx.First(&paused, parent.Instance.ID).Error; err != nil {
				return err
			}
			if !paused.Paused || paused.PauseReason == "" || paused.PausedAt == nil {
				return fmt.Errorf("%s setup did not pause parent: %+v", action, paused)
			}
			if action == "withdraw" {
				if _, err := WithdrawInstance(
					tx, actor, parent.Instance.ID,
					WithdrawInput{Comment: fmt.Sprintf("终止 %d", index)},
				); err != nil {
					return err
				}
			} else {
				if _, err := CloseInstance(
					tx, actor, parent.Instance.ID,
					CloseInput{Reason: fmt.Sprintf("终止 %d", index)},
				); err != nil {
					return err
				}
			}
			var closed model.FlowInstance
			if err := tx.First(&closed, parent.Instance.ID).Error; err != nil {
				return err
			}
			if closed.Status != model.FlowInstanceStatusClosed ||
				closed.Paused || closed.PauseReason != "" ||
				closed.PausedAt != nil {
				return fmt.Errorf("%s left paused tombstone: %+v", action, closed)
			}
			var closedChild model.FlowInstance
			if err := tx.First(&closedChild, child.ID).Error; err != nil {
				return err
			}
			if closedChild.Status != model.FlowInstanceStatusClosed {
				return fmt.Errorf(
					"%s did not close rejected child: %+v", action, closedChild,
				)
			}
			if err := requireFlowAuditTransition(
				tx, model.FlowInstance{}.TableName(), closedChild.ID,
				"rejected child "+action, "status",
				rejectedChild.Status, closedChild.Status,
			); err != nil {
				return err
			}
			for _, transition := range []struct {
				field    string
				oldValue any
				newValue any
			}{
				{"status", paused.Status, closed.Status},
				{"finish_time", paused.FinishTime, closed.FinishTime},
				{"paused", paused.Paused, closed.Paused},
				{"pause_reason", paused.PauseReason, closed.PauseReason},
				{"paused_at", paused.PausedAt, closed.PausedAt},
			} {
				if err := requireFlowAuditTransition(
					tx, model.FlowInstance{}.TableName(), closed.ID,
					"paused parent "+action, transition.field,
					transition.oldValue, transition.newValue,
				); err != nil {
					return err
				}
			}
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("paused parent termination test: %v", err)
	}
}

func TestSubflowRuntimeRejectsRealRecursionAndDepthThroughServices(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback subflow recursion depth service test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("d18c_recursion_admin_%d", suffix),
			Nickname: "递归深度管理员", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		detail, err := createAdvancedTestEntity(
			tx, admin, "递归深度实体", fmt.Sprintf("d18c_recursion_entity_%d", suffix),
			[]entity.FieldInput{{Field: "memo", Type: "input", Label: "说明", Sort: 1}},
		)
		if err != nil {
			return err
		}
		aFlowID, aVersionID, err := publishAdvancedTestFlow(
			tx, admin, "递归 A", fmt.Sprintf("d18c_recursion_a_%d", suffix),
			detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"approve"}},
				advancedApprovalNode("approve", "A 审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		bFlowID, bVersionID, err := publishAdvancedTestFlow(
			tx, admin, "递归 B", fmt.Sprintf("d18c_recursion_b_%d", suffix),
			detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"subflow"}},
				{
					"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
					"nodeTo": []string{"after"},
					"nodeProperty": map[string]any{"subflowConfig": map[string]any{
						"flowId": aFlowID, "flowVersionId": aVersionID,
					}},
				},
				advancedApprovalNode("after", "B 后审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		if _, err := OfflineDefinition(tx, actor, aFlowID); err != nil {
			return err
		}
		if _, err := SaveDefinitionDesign(tx, actor, aFlowID, SaveDefinitionDesignInput{
			FlowJSON: JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"subflow"}},
				{
					"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
					"nodeTo": []string{"after"},
					"nodeProperty": map[string]any{"subflowConfig": map[string]any{
						"flowId": bFlowID, "flowVersionId": bVersionID,
					}},
				},
				advancedApprovalNode("after", "A 后审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		}); err != nil {
			return err
		}
		if _, err := PublishDefinition(tx, actor, aFlowID); err != nil {
			return err
		}
		root, err := CreateInstance(
			tx, actor, aFlowID, CreateInstanceInput{Data: map[string]any{"memo": "递归"}},
		)
		if err != nil {
			return err
		}
		var descendants []model.FlowInstance
		if err := tx.Where(
			"parent_instance_id > 0",
		).Order("id asc").Find(&descendants).Error; err != nil {
			return err
		}
		var recursiveChild model.FlowInstance
		foundRecursiveChild := false
		for _, descendant := range descendants {
			if descendant.ParentInstanceID == root.Instance.ID {
				recursiveChild = descendant
				foundRecursiveChild = true
				break
			}
		}
		if !foundRecursiveChild || !recursiveChild.Paused ||
			!strings.Contains(recursiveChild.PauseReason, "递归") {
			return fmt.Errorf(
				"real recursive child = %+v", recursiveChild,
			)
		}
		var secondGeneration int64
		if err := tx.Model(&model.FlowInstance{}).
			Where("parent_instance_id = ?", recursiveChild.ID).
			Count(&secondGeneration).Error; err != nil {
			return err
		}
		if secondGeneration != 0 {
			return fmt.Errorf("real recursion created %d grandchildren", secondGeneration)
		}

		nextFlowID, nextVersionID, err := publishAdvancedTestFlow(
			tx, admin, "深度末端审批",
			fmt.Sprintf("d18c_depth_end_%d", suffix),
			detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"approve"}},
				advancedApprovalNode("approve", "末端审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		for level := maxFlowSubflowDepth; level >= 1; level-- {
			nextFlowID, nextVersionID, err = publishAdvancedTestFlow(
				tx, admin, fmt.Sprintf("深度第 %d 层", level),
				fmt.Sprintf("d18c_depth_level_%d_%d", suffix, level),
				detail.Entity.ID,
				JSONList{
					{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"subflow"}},
					{
						"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
						"nodeTo": []string{"after"},
						"nodeProperty": map[string]any{"subflowConfig": map[string]any{
							"flowId": nextFlowID, "flowVersionId": nextVersionID,
						}},
					},
					advancedApprovalNode(
						"after", fmt.Sprintf("第 %d 层后续审批", level), "end", admin,
					),
					{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
				},
			)
			if err != nil {
				return err
			}
		}
		depthFlowID, _, err := publishAdvancedTestFlow(
			tx, admin, "深度根流程", fmt.Sprintf("d18c_depth_root_%d", suffix),
			detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"subflow"}},
				{
					"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
					"nodeTo": []string{"after"},
					"nodeProperty": map[string]any{"subflowConfig": map[string]any{
						"flowId": nextFlowID, "flowVersionId": nextVersionID,
					}},
				},
				advancedApprovalNode("after", "深度后审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		depthRoot, err := CreateInstance(
			tx, actor, depthFlowID,
			CreateInstanceInput{Data: map[string]any{"memo": "depth"}},
		)
		if err != nil {
			return err
		}
		currentParentID := depthRoot.Instance.ID
		for depth := 1; depth <= maxFlowSubflowDepth; depth++ {
			var child model.FlowInstance
			if err := tx.Where(
				"parent_instance_id = ?", currentParentID,
			).First(&child).Error; err != nil {
				return fmt.Errorf(
					"real depth chain missing level %d below #%d: %w",
					depth, currentParentID, err,
				)
			}
			if child.NestingDepth != depth {
				return fmt.Errorf(
					"real depth chain level %d has nesting depth %d",
					depth, child.NestingDepth,
				)
			}
			currentParentID = child.ID
		}
		var deepest model.FlowInstance
		if err := tx.First(&deepest, currentParentID).Error; err != nil {
			return err
		}
		if !deepest.Paused ||
			!strings.Contains(deepest.PauseReason, "嵌套深度") {
			return fmt.Errorf("depth-limited deepest instance = %+v", deepest)
		}
		var rejectedChildren int64
		if err := tx.Model(&model.FlowInstance{}).
			Where("parent_instance_id = ?", deepest.ID).
			Count(&rejectedChildren).Error; err != nil {
			return err
		}
		if rejectedChildren != 0 {
			return fmt.Errorf(
				"depth limit created %d children beyond level %d",
				rejectedChildren, maxFlowSubflowDepth,
			)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("subflow recursion depth service test: %v", err)
	}
}

func TestSubflowFixedVersionTypeAndFailureRoutesUseValidateAndPublish(
	t *testing.T,
) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback subflow fixed type design test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("d18c_design_admin_%d", suffix),
			Nickname: "固定版本设计管理员", Status: model.UserStatusEnabled, IsSuper: true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		actor := Actor{UID: admin.ID, DeptID: admin.DeptID, IsSuper: true}
		detail, err := createAdvancedTestEntity(
			tx, admin, "固定版本设计实体", fmt.Sprintf("d18c_design_entity_%d", suffix),
			[]entity.FieldInput{{Field: "memo", Type: "input", Label: "说明", Sort: 1}},
		)
		if err != nil {
			return err
		}
		normal, err := CreateDefinition(tx, actor, CreateDefinitionInput{
			Name: "普通旧版本", APIName: fmt.Sprintf("d18c_normal_old_%d", suffix),
			FormMode: model.FlowFormModeReference,
			EntityID: detail.Entity.ID, Type: model.FlowKindNormal,
		})
		if err != nil {
			return err
		}
		if _, err := PublishDefinition(tx, actor, normal.Definition.ID); err != nil {
			return err
		}
		var oldVersion model.FlowDesignVersion
		if err := tx.Where(
			"flow_id = ? AND source = ?", normal.Definition.ID,
			model.FlowDesignVersionSourcePublish,
		).Order("version_no desc").First(&oldVersion).Error; err != nil {
			return err
		}
		if _, err := OfflineDefinition(tx, actor, normal.Definition.ID); err != nil {
			return err
		}
		if err := tx.Model(&model.FlowDefinition{}).
			Where("id = ?", normal.Definition.ID).
			Update("type", model.FlowKindApproval).Error; err != nil {
			return err
		}
		if _, err := SaveDefinitionDesign(
			tx, actor, normal.Definition.ID, SaveDefinitionDesignInput{
				FlowJSON: JSONList{
					{
						"nodeId": "start", "nodeType": FlowNodeTypeNumStart,
						"nodeTo": []string{"approve"},
					},
					advancedApprovalNode("approve", "当前审批版本", "end", admin),
					{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
				},
			},
		); err != nil {
			return err
		}
		if _, err := PublishDefinition(tx, actor, normal.Definition.ID); err != nil {
			return err
		}
		parent, err := CreateDefinition(tx, actor, CreateDefinitionInput{
			Name: "固定旧版本父流程", APIName: fmt.Sprintf("d18c_type_parent_%d", suffix),
			FormMode: model.FlowFormModeReference,
			EntityID: detail.Entity.ID, Type: model.FlowKindApproval,
		})
		if err != nil {
			return err
		}
		typeNodes := []map[string]any{
			{
				"nodeId": "start", "nodeType": FlowNodeTypeNumStart,
				"nodeTo": []string{"subflow"},
			},
			{
				"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
				"nodeTo": []string{"after_type"},
				"nodeProperty": map[string]any{"subflowConfig": map[string]any{
					"flowId": normal.Definition.ID, "flowVersionId": oldVersion.ID,
				}},
			},
			advancedApprovalNode("after_type", "类型校验后审批", "end", admin),
			{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
		}
		check, err := ValidateFlowDesign(
			tx, actor, parent.Definition.ID, DesignCheckInput{
				SaveDefinitionDesignInput: SaveDefinitionDesignInput{
					FlowJSON: typeNodes,
				},
				ClientRevision: 1,
			},
		)
		if err != nil {
			return err
		}
		if !designHasRule(check.Issues, "subflow.version_type_invalid") {
			return fmt.Errorf("fixed normal version bypassed design check: %+v", check.Issues)
		}
		if _, err := SaveDefinitionDesign(
			tx, actor, parent.Definition.ID, SaveDefinitionDesignInput{
				FlowJSON: typeNodes,
			},
		); err != nil {
			return err
		}
		if _, err := PublishDefinition(tx, actor, parent.Definition.ID); err == nil {
			return fmt.Errorf("fixed normal version bypassed publish validation")
		}

		runtimeHostID, _, err := publishAdvancedTestFlow(
			tx, admin, "固定版本运行时宿主",
			fmt.Sprintf("d18c_type_runtime_host_%d", suffix),
			detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"approve"}},
				advancedApprovalNode("approve", "宿主审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		hostInstance, err := CreateInstance(
			tx, actor, runtimeHostID, CreateInstanceInput{Data: map[string]any{"memo": "host"}},
		)
		if err != nil {
			return err
		}
		var host model.FlowInstance
		if err := tx.First(&host, hostInstance.Instance.ID).Error; err != nil {
			return err
		}
		branch := model.FlowBranch{
			InstanceID: host.ID,
			NodeKey:    "approve",
			Status:     model.FlowBranchStatusActive,
			Version:    1,
		}
		if err := tx.Create(&branch).Error; err != nil {
			return err
		}
		hostRecord, err := entity.GetRecordForAutomation(
			tx, detail.Entity, detail.Fields, host.RecordID,
			admin.ID, admin.DeptID, true,
		)
		if err != nil {
			return err
		}
		guardNode := FlowNodeDTO{
			NodeKey: "guard", Type: model.FlowNodeTypeSubflow,
			NodePropertyJSON: map[string]any{"subflowConfig": map[string]any{
				"flowId": normal.Definition.ID, "flowVersionId": oldVersion.ID,
			}},
		}
		config, err := flowSubflowActionConfig(nodePropertyMap(guardNode))
		if err != nil {
			return err
		}
		execution := model.FlowNodeExecution{
			InstanceID: host.ID, BranchID: branch.ID,
			NodeKey: "guard", NodeType: model.FlowNodeTypeSubflow,
			RoundNo: 1, Status: model.FlowNodeExecutionStatusPending,
		}
		if _, err := createSubflowChildInstanceTx(
			tx, actor, &host, &branch, execution, guardNode, config,
			hostRecord, detail.Fields,
		); err == nil || !strings.Contains(err.Error(), "不是审批流程") {
			return fmt.Errorf("runtime accepted fixed normal version: %v", err)
		}
		var runtimeChildren int64
		if err := tx.Model(&model.FlowInstance{}).
			Where("parent_instance_id = ?", host.ID).
			Count(&runtimeChildren).Error; err != nil {
			return err
		}
		if runtimeChildren != 0 {
			return fmt.Errorf("runtime fixed-version rejection created %d children", runtimeChildren)
		}

		childFlowID, childVersionID, err := publishAdvancedTestFlow(
			tx, admin, "异常走向合法子流程",
			fmt.Sprintf("d18c_route_child_%d", suffix), detail.Entity.ID,
			JSONList{
				{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"approve"}},
				advancedApprovalNode("approve", "走向子审批", "end", admin),
				{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
			},
		)
		if err != nil {
			return err
		}
		valid, err := CreateDefinition(tx, actor, CreateDefinitionInput{
			Name: "异常走向可达", APIName: fmt.Sprintf("d18c_route_valid_%d", suffix),
			FormMode: model.FlowFormModeReference,
			EntityID: detail.Entity.ID, Type: model.FlowKindApproval,
		})
		if err != nil {
			return err
		}
		validNodes := JSONList{
			{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"subflow"}},
			{
				"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
				"nodeTo": []string{"end"},
				"nodeProperty": map[string]any{"subflowConfig": map[string]any{
					"flowId": childFlowID, "flowVersionId": childVersionID,
					"closeNextNodeId": "recovery",
				}},
			},
			advancedApprovalNode("recovery", "异常恢复审批", "end", admin),
			{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
		}
		validCheck, err := ValidateFlowDesign(
			tx, actor, valid.Definition.ID, DesignCheckInput{
				SaveDefinitionDesignInput: SaveDefinitionDesignInput{
					FlowJSON: validNodes,
				},
				ClientRevision: 1,
			},
		)
		if err != nil {
			return err
		}
		if designHasRule(validCheck.Issues, "unreachable") {
			return fmt.Errorf("failure route node falsely unreachable: %+v", validCheck.Issues)
		}
		if _, err := SaveDefinitionDesign(
			tx, actor, valid.Definition.ID, SaveDefinitionDesignInput{
				FlowJSON: validNodes,
			},
		); err != nil {
			return err
		}
		if _, err := PublishDefinition(tx, actor, valid.Definition.ID); err != nil {
			return fmt.Errorf("publish valid failure route: %w", err)
		}

		cyclic, err := CreateDefinition(tx, actor, CreateDefinitionInput{
			Name: "异常走向环路", APIName: fmt.Sprintf("d18c_route_cycle_%d", suffix),
			FormMode: model.FlowFormModeReference,
			EntityID: detail.Entity.ID, Type: model.FlowKindApproval,
		})
		if err != nil {
			return err
		}
		cycleNodes := JSONList{
			{"nodeId": "start", "nodeType": FlowNodeTypeNumStart, "nodeTo": []string{"subflow"}},
			{
				"nodeId": "subflow", "nodeType": FlowNodeTypeNumSubflow,
				"nodeTo": []string{"end"},
				"nodeProperty": map[string]any{"subflowConfig": map[string]any{
					"flowId": childFlowID, "flowVersionId": childVersionID,
					"closeNextNodeId": "loop",
				}},
			},
			advancedApprovalNode("loop", "异常环路审批", "subflow", admin),
			{"nodeId": "end", "nodeType": FlowNodeTypeNumEnd},
		}
		cycleCheck, err := ValidateFlowDesign(
			tx, actor, cyclic.Definition.ID, DesignCheckInput{
				SaveDefinitionDesignInput: SaveDefinitionDesignInput{
					FlowJSON: cycleNodes,
				},
				ClientRevision: 1,
			},
		)
		if err != nil {
			return err
		}
		if !designHasRule(cycleCheck.Issues, "flow.cycle") {
			return fmt.Errorf("failure route cycle missing from design check: %+v", cycleCheck.Issues)
		}
		if _, err := SaveDefinitionDesign(
			tx, actor, cyclic.Definition.ID, SaveDefinitionDesignInput{
				FlowJSON: cycleNodes,
			},
		); err != nil {
			return err
		}
		if _, err := PublishDefinition(tx, actor, cyclic.Definition.ID); err == nil {
			return fmt.Errorf("publish accepted failure route cycle")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("subflow fixed type and failure route design test: %v", err)
	}
}

func designHasRule(issues []design.Issue, rule string) bool {
	for _, issue := range issues {
		if issue.Rule == rule {
			return true
		}
	}
	return false
}

func requireFlowAuditFields(
	tx *gorm.DB,
	table string,
	pk int64,
	label string,
	fields ...string,
) error {
	var audited []string
	if err := tx.Model(&model.SystemLog{}).
		Where(
			"table_name = ? AND pk_id = ? AND event = ?",
			table, pk, model.LogEventUpdate,
		).
		Pluck("field", &audited).Error; err != nil {
		return err
	}
	for _, field := range fields {
		if !containsString(audited, field) {
			return fmt.Errorf("%s audit missing %s: %v", label, field, audited)
		}
	}
	return nil
}

func requireFlowAuditTransition(
	tx *gorm.DB,
	table string,
	pk int64,
	label, field string,
	oldValue, newValue any,
) error {
	var count int64
	if err := tx.Model(&model.SystemLog{}).
		Where(
			"table_name = ? AND pk_id = ? AND event = ? AND field = ? "+
				"AND old_value = ? AND new_value = ?",
			table, pk, model.LogEventUpdate, field,
			valueText(oldValue), valueText(newValue),
		).
		Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf(
			"%s audit transition missing: %s %q -> %q",
			label, field, valueText(oldValue), valueText(newValue),
		)
	}
	return nil
}
