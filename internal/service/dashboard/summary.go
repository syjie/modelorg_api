// Package dashboard 提供工作台汇总数据查询。
package dashboard

import (
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

// Stats 工作台指标卡数据。
type Stats struct {
	PublishedEntities int64 `json:"published_entities"`
	PublishedFlows    int64 `json:"published_flows"`
	PendingTasks      int64 `json:"pending_tasks"`
	UnreadMessages    int64 `json:"unread_messages"`
}

// TodoItem 待我处理的审批任务摘要。
type TodoItem struct {
	TaskID     int64     `json:"task_id"`
	InstanceID int64     `json:"instance_id"`
	Title      string    `json:"title"`
	FlowName   string    `json:"flow_name"`
	NodeName   string    `json:"node_name"`
	CreateTime time.Time `json:"create_time"`
}

// RecentItem 我发起的流程实例摘要。
type RecentItem struct {
	InstanceID int64     `json:"instance_id"`
	Title      string    `json:"title"`
	FlowName   string    `json:"flow_name"`
	Status     int       `json:"status"`
	UpdateTime time.Time `json:"update_time"`
}

// Summary 工作台聚合返回结构。
type Summary struct {
	Stats   Stats        `json:"stats"`
	Todos   []TodoItem   `json:"todos"`
	Recents []RecentItem `json:"recents"`
}

func runningInstanceIDs(db *gorm.DB) *gorm.DB {
	return db.Model(&model.FlowInstance{}).
		Select("id").
		Where("status = ?", model.FlowInstanceStatusRunning)
}

func flowNamesByID(db *gorm.DB, flowIDs []int64) (map[int64]string, error) {
	names := make(map[int64]string, len(flowIDs))
	if len(flowIDs) == 0 {
		return names, nil
	}
	var definitions []model.FlowDefinition
	if err := db.Select("id", "name").Where("id IN ?", flowIDs).Find(&definitions).Error; err != nil {
		return nil, err
	}
	for _, definition := range definitions {
		names[definition.ID] = definition.Name
	}
	return names, nil
}

// GetSummary 汇总当前用户的工作台数据（指标、待办、最近流程）。
func GetSummary(db *gorm.DB, uid int64, isSuper bool) (Summary, error) {
	out := Summary{Todos: make([]TodoItem, 0), Recents: make([]RecentItem, 0)}

	if err := db.Model(&model.Entity{}).
		Where("status = ?", model.EntityStatusPublished).
		Count(&out.Stats.PublishedEntities).Error; err != nil {
		return out, err
	}
	if err := db.Model(&model.FlowDefinition{}).
		Where("status = ?", model.FlowStatusPublished).
		Count(&out.Stats.PublishedFlows).Error; err != nil {
		return out, err
	}
	if err := db.Model(&model.Message{}).
		Where("receiver_uid = ? AND is_read = ? AND is_deleted = ?", uid, false, false).
		Count(&out.Stats.UnreadMessages).Error; err != nil {
		return out, err
	}

	pendingScope := func() *gorm.DB {
		return db.Model(&model.FlowTask{}).
			Where("assignee_uid = ? AND status = ? AND is_current = ?", uid, model.FlowTaskStatusPending, true).
			Where("instance_id IN (?)", runningInstanceIDs(db))
	}
	if err := pendingScope().Count(&out.Stats.PendingTasks).Error; err != nil {
		return out, err
	}

	var tasks []model.FlowTask
	if err := pendingScope().Order("create_time DESC").Limit(5).Find(&tasks).Error; err != nil {
		return out, err
	}
	taskInstanceIDs := make([]int64, 0, len(tasks))
	for _, task := range tasks {
		taskInstanceIDs = append(taskInstanceIDs, task.InstanceID)
	}
	taskInstances := make(map[int64]model.FlowInstance, len(taskInstanceIDs))
	if len(taskInstanceIDs) > 0 {
		var instances []model.FlowInstance
		if err := db.Where("id IN ?", taskInstanceIDs).Find(&instances).Error; err != nil {
			return out, err
		}
		for _, instance := range instances {
			taskInstances[instance.ID] = instance
		}
	}

	var recentInstances []model.FlowInstance
	if err := db.Where("applicant_uid = ?", uid).
		Order("update_time DESC").
		Limit(5).
		Find(&recentInstances).Error; err != nil {
		return out, err
	}

	flowIDSet := make(map[int64]struct{})
	for _, instance := range taskInstances {
		flowIDSet[instance.FlowID] = struct{}{}
	}
	for _, instance := range recentInstances {
		flowIDSet[instance.FlowID] = struct{}{}
	}
	flowIDs := make([]int64, 0, len(flowIDSet))
	for id := range flowIDSet {
		flowIDs = append(flowIDs, id)
	}
	flowNames, err := flowNamesByID(db, flowIDs)
	if err != nil {
		return out, err
	}
	titleAccess := make(map[int64]bool)
	titleReadable := func(entityID int64) (bool, error) {
		if readable, exists := titleAccess[entityID]; exists {
			return readable, nil
		}
		readable, err := entity.CanViewEntityTitle(db, entityID, uid, isSuper)
		if err != nil {
			return false, err
		}
		titleAccess[entityID] = readable
		return readable, nil
	}

	for _, task := range tasks {
		instance, ok := taskInstances[task.InstanceID]
		if !ok {
			continue
		}
		readable, err := titleReadable(instance.EntityID)
		if err != nil {
			return out, err
		}
		title := ""
		if readable {
			title = instance.Title
		}
		out.Todos = append(out.Todos, TodoItem{
			TaskID:     task.ID,
			InstanceID: task.InstanceID,
			Title:      title,
			FlowName:   flowNames[instance.FlowID],
			NodeName:   task.NodeName,
			CreateTime: task.CreateTime,
		})
	}
	for _, instance := range recentInstances {
		readable, err := titleReadable(instance.EntityID)
		if err != nil {
			return out, err
		}
		title := ""
		if readable {
			title = instance.Title
		}
		out.Recents = append(out.Recents, RecentItem{
			InstanceID: instance.ID,
			Title:      title,
			FlowName:   flowNames[instance.FlowID],
			Status:     instance.Status,
			UpdateTime: instance.UpdateTime,
		})
	}
	return out, nil
}
