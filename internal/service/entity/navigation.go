package entity

import (
	"errors"
	"fmt"
	"strings"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/service/system"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// NavigationItem 实体管理树所需的实体名称和归属信息。
type NavigationItem struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	ModuleID    int64  `json:"module_id"`
	DirectoryID int64  `json:"directory_id"`
	MenuID      int64  `json:"menu_id"`
	Status      int    `json:"-"`
}

// ListEntityNavigation 返回管理端完整实体目录，包括未归属、草稿、禁用和隐藏菜单的实体。
func ListEntityNavigation(db *gorm.DB) ([]NavigationItem, error) {
	items := make([]NavigationItem, 0)
	if err := withEntityNavigation(db, managedEntityQuery(db)).
		Joins("LEFT JOIN ya_menu AS nav_module ON nav_module.id = ya_entity.module_id").
		Select("ya_entity.id, ya_entity.name, ya_entity.module_id, ya_entity.status, COALESCE(nav.id, 0) AS menu_id, COALESCE(nav_directory.id, 0) AS directory_id").
		Order(entityNavigationOrder).Scan(&items).Error; err != nil {
		return nil, err
	}
	draftIDs := make([]int64, 0)
	for _, item := range items {
		if item.Status == model.EntityStatusDraft {
			draftIDs = append(draftIDs, item.ID)
		}
	}
	if len(draftIDs) == 0 {
		return items, nil
	}
	var drafts []model.EntityDesignDraft
	if err := db.Select("entity_id", "design_json").Where("entity_id IN ? AND source <> ?", draftIDs, "online").Find(&drafts).Error; err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(drafts))
	for _, draft := range drafts {
		snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(snapshot.Entity.Name) != "" {
			names[draft.EntityID] = snapshot.Entity.Name
		}
	}
	for i := range items {
		if name, ok := names[items[i].ID]; ok {
			items[i].Name = name
		}
	}
	return items, nil
}

// NavigationInput 修改所属模块、目录和菜单显示；nil 表示保留原配置。
type NavigationInput struct {
	ModuleID    *int64 `json:"module_id"`
	DirectoryID *int64 `json:"directory_id"`
	MenuVisible *bool  `json:"menu_visible"`
}

func createModuleMenu(tx *gorm.DB, uid int64, e *model.Entity, directoryID int64, visible bool) error {
	parentID, err := system.ValidateEntityMenuParent(tx, e.ModuleID, directoryID)
	if err != nil {
		return err
	}
	status := 0
	if visible {
		status = 1
	}
	_, err = system.CreateMenu(tx, system.Actor{UID: uid, IsSuper: true}, system.CreateMenuInput{
		ParentID: parentID, Title: e.Name, TargetType: model.MenuTargetTypeEntity, TargetID: e.ID, Icon: "folder_open", Status: &status,
	})
	return err
}

// UpdateEntityNavigation 调整实体归属与菜单配置，保留已有菜单和授权 ID。
func UpdateEntityNavigation(db *gorm.DB, uid, id int64, input NavigationInput) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var e model.Entity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&e, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrEntityNotFound
			}
			return err
		}
		if e.IsSystem || e.OwnerEntityID != nil {
			return ErrNoPermission
		}
		moduleID := e.ModuleID
		if input.ModuleID != nil {
			moduleID = *input.ModuleID
		}
		if moduleID < 0 {
			return system.ErrEntityMenuModuleRequired
		}
		var requestedParent int64
		directoryID := int64(0)
		if input.DirectoryID != nil {
			directoryID = *input.DirectoryID
		}
		if moduleID == 0 && directoryID != 0 {
			return system.ErrMenuHierarchy
		}
		if moduleID > 0 {
			parentID, err := system.ValidateEntityMenuParent(tx, moduleID, directoryID)
			if err != nil {
				return err
			}
			if input.DirectoryID != nil {
				requestedParent = parentID
			}
		}
		var menus []model.Menu
		if err := tx.Where("target_type = ? AND target_id = ?", model.MenuTargetTypeEntity, id).Order("status desc, id asc").Find(&menus).Error; err != nil {
			return err
		}
		// 实体菜单可以直接隶属模块或其目录。
		var groups []model.Menu
		if err := tx.Select("id", "parent_id").Where("target_type = ? AND parent_id IN ?", model.MenuTargetTypeGroup, []int64{e.ModuleID, moduleID}).Find(&groups).Error; err != nil {
			return err
		}
		parentModules := make(map[int64]int64, len(groups))
		for _, group := range groups {
			if group.ParentID != 0 {
				parentModules[group.ID] = group.ParentID
			}
		}
		parentModule := func(parentID int64) int64 {
			if module, ok := parentModules[parentID]; ok {
				return module
			}
			return parentID
		}
		visible := false
		var destination, source *model.Menu
		for i := range menus {
			menu := &menus[i]
			visible = visible || menu.Status == 1
			if moduleID > 0 && parentModule(menu.ParentID) == moduleID && destination == nil {
				destination = menu
			}
			if parentModule(menu.ParentID) == e.ModuleID && source == nil {
				source = menu
			}
		}
		if input.MenuVisible != nil {
			visible = *input.MenuVisible
		}
		if moduleID == 0 {
			if input.MenuVisible != nil && *input.MenuVisible {
				return system.ErrEntityMenuModuleRequired
			}
			visible = false
		}
		status := 0
		if visible {
			status = 1
		}
		actor := system.Actor{UID: uid, IsSuper: true}
		if moduleID > 0 {
			if destination == nil && source != nil {
				destination = source
			}
			if destination == nil && len(menus) > 0 {
				destination = &menus[0]
			}
			if destination == nil {
				target := e
				target.ModuleID = moduleID
				directoryID := int64(0)
				if requestedParent != 0 && requestedParent != moduleID {
					directoryID = requestedParent
				}
				if err := createModuleMenu(tx, uid, &target, directoryID, visible); err != nil {
					return err
				}
			} else {
				parentID := moduleID
				if parentModule(destination.ParentID) == moduleID {
					parentID = destination.ParentID
				}
				if requestedParent != 0 {
					parentID = requestedParent
				}
				if _, err := system.UpdateMenu(tx, actor, destination.ID, system.UpdateMenuInput{ParentID: &parentID, Title: &e.Name, Status: &status}); err != nil {
					return err
				}
			}
		}
		for _, menu := range menus {
			if destination != nil && menu.ID == destination.ID {
				continue
			}
			if !visible || (moduleID != e.ModuleID && parentModule(menu.ParentID) == e.ModuleID) {
				hidden := 0
				if _, err := system.UpdateMenu(tx, actor, menu.ID, system.UpdateMenuInput{Status: &hidden}); err != nil {
					return err
				}
			}
		}
		if e.ModuleID != moduleID {
			oldModuleID := e.ModuleID
			if err := tx.Model(&e).Update("module_id", moduleID).Error; err != nil {
				return err
			}
			return audit.Record(tx, e.TableName(), e.ID, model.LogEventUpdate, "module_id", fmt.Sprint(oldModuleID), fmt.Sprint(moduleID), uid)
		}
		return nil
	})
}
