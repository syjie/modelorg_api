package system

import (
	"errors"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

var (
	// ErrRuntimeForbidden 无权访问应用端运行目标。
	ErrRuntimeForbidden = errors.New("无权限访问该资源")
)

func loadUserEnabledMenus(db *gorm.DB, uid int64) ([]model.Menu, error) {
	if uid <= 0 {
		return []model.Menu{}, nil
	}
	grantedIDs, err := loadUserGrantedMenuIDs(db, uid)
	if err != nil {
		return nil, err
	}
	if len(grantedIDs) == 0 {
		return []model.Menu{}, nil
	}
	menus := make([]model.Menu, 0)
	if err := db.Session(&gorm.Session{NewDB: true}).
		Where("id IN ? AND status = ?", grantedIDs, statusEnabled).
		Find(&menus).Error; err != nil {
		return nil, err
	}
	return menus, nil
}

func userHasMenuTarget(db *gorm.DB, uid int64, targetType string, targetID int64) (bool, error) {
	menus, err := loadUserEnabledMenus(db, uid)
	if err != nil {
		return false, err
	}
	for _, m := range menus {
		if m.TargetType == targetType && m.TargetID == targetID {
			return true, nil
		}
	}
	return false, nil
}

// CheckRuntimeEntityAccess 校验应用端实体数据读写权限：目标实体必须已发布，普通用户需有指向该实体的启用菜单。
func CheckRuntimeEntityAccess(db *gorm.DB, actor Actor, entityID int64) error {
	var e model.Entity
	if err := db.Session(&gorm.Session{NewDB: true}).
		Select("id", "status", "owner_entity_id").
		First(&e, entityID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrRuntimeForbidden
		}
		return err
	}
	if e.Status != model.EntityStatusPublished || e.OwnerEntityID != nil {
		return ErrRuntimeForbidden
	}
	if actor.IsSuper {
		return nil
	}
	ok, err := userHasMenuTarget(db, actor.UID, model.MenuTargetTypeEntity, entityID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrRuntimeForbidden
	}
	return nil
}

// CheckRuntimeEntitySchemaAccess 校验应用端表单元数据读取：目标必须已发布，
// 普通用户可使用实体菜单、绑定目标的已发布流程菜单，或绑定其主表且引用该明细实体的已发布流程菜单。
func CheckRuntimeEntitySchemaAccess(db *gorm.DB, actor Actor, entityID int64) error {
	var e model.Entity
	if err := db.Session(&gorm.Session{NewDB: true}).
		Select("id", "status").
		First(&e, entityID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrRuntimeForbidden
		}
		return err
	}
	if e.Status != model.EntityStatusPublished {
		return ErrRuntimeForbidden
	}
	if actor.IsSuper {
		return nil
	}
	menus, err := loadUserEnabledMenus(db, actor.UID)
	if err != nil {
		return err
	}
	flowIDs := make([]int64, 0)
	seenFlow := make(map[int64]struct{})
	for _, m := range menus {
		if m.TargetType == model.MenuTargetTypeEntity && m.TargetID == entityID {
			return nil
		}
		if m.TargetType == model.MenuTargetTypeFlow && m.TargetID > 0 {
			if _, ok := seenFlow[m.TargetID]; !ok {
				seenFlow[m.TargetID] = struct{}{}
				flowIDs = append(flowIDs, m.TargetID)
			}
		}
	}
	if len(flowIDs) == 0 {
		return ErrRuntimeForbidden
	}
	var count int64
	if err := db.Session(&gorm.Session{NewDB: true}).
		Model(&model.FlowDefinition{}).
		Where("id IN ? AND entity_id = ? AND status = ?",
			flowIDs, entityID, model.FlowStatusPublished).
		Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	var parentIDs []int64
	if err := db.Session(&gorm.Session{NewDB: true}).
		Model(&model.EntityRelation{}).
		Where(
			"target_entity_id = ? AND type IN ?",
			entityID,
			[]string{"master_detail", "masterDetail", "subform"},
		).
		Distinct().
		Pluck("entity_id", &parentIDs).Error; err != nil {
		return err
	}
	if len(parentIDs) == 0 {
		return ErrRuntimeForbidden
	}
	if err := db.Session(&gorm.Session{NewDB: true}).
		Model(&model.FlowDefinition{}).
		Joins(
			"JOIN ya_entity parent_entity ON parent_entity.id = ya_flow_definition.entity_id",
		).
		Where(
			"ya_flow_definition.id IN ? AND ya_flow_definition.entity_id IN ? AND ya_flow_definition.status = ? AND parent_entity.status = ?",
			flowIDs,
			parentIDs,
			model.FlowStatusPublished,
			model.EntityStatusPublished,
		).
		Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return ErrRuntimeForbidden
	}
	return nil
}

// CheckRuntimeFlowAccess 校验应用端流程发起/读取权限：流程及其绑定实体必须已发布，普通用户需有指向该流程的启用菜单。
func CheckRuntimeFlowAccess(db *gorm.DB, actor Actor, flowID int64) error {
	var flow model.FlowDefinition
	if err := db.Session(&gorm.Session{NewDB: true}).
		Select("id", "status", "entity_id").
		First(&flow, flowID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrRuntimeForbidden
		}
		return err
	}
	if flow.Status != model.FlowStatusPublished {
		return ErrRuntimeForbidden
	}
	var entity model.Entity
	if err := db.Session(&gorm.Session{NewDB: true}).
		Select("id", "status").
		First(&entity, flow.EntityID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrRuntimeForbidden
		}
		return err
	}
	if entity.Status != model.EntityStatusPublished {
		return ErrRuntimeForbidden
	}
	if actor.IsSuper {
		return nil
	}
	return CheckRuntimeFlowMenuAccess(db, actor, flowID)
}

// CheckRuntimeFlowMenuAccess 校验普通用户是否获得应用端指定流程的启用菜单。
func CheckRuntimeFlowMenuAccess(db *gorm.DB, actor Actor, flowID int64) error {
	if actor.IsSuper {
		return nil
	}
	ok, err := userHasMenuTarget(db, actor.UID, model.MenuTargetTypeFlow, flowID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrRuntimeForbidden
	}
	return nil
}

// RuntimeFlowAccessIDs 返回普通用户可发起的流程目标 ID；restricted=false 表示超管无需按菜单过滤。
func RuntimeFlowAccessIDs(db *gorm.DB, actor Actor) (ids []int64, restricted bool, err error) {
	if actor.IsSuper {
		return nil, false, nil
	}
	menus, err := loadUserEnabledMenus(db, actor.UID)
	if err != nil {
		return nil, true, err
	}
	ids = make([]int64, 0)
	seen := make(map[int64]struct{})
	for _, m := range menus {
		if m.TargetType != model.MenuTargetTypeFlow || m.TargetID <= 0 {
			continue
		}
		if _, ok := seen[m.TargetID]; ok {
			continue
		}
		seen[m.TargetID] = struct{}{}
		ids = append(ids, m.TargetID)
	}
	return ids, true, nil
}
