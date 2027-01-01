package entity

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/service/system"
)

// EnableEntity 恢复最后一个发布版本，保留未发布草稿。
func EnableEntity(db *gorm.DB, uid, id int64) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, id); err != nil {
			return err
		}
		snapshot, err := currentDesignSnapshot(tx, id)
		if err != nil {
			return err
		}
		current := snapshot.Entity
		if current.Status != model.EntityStatusOffline || current.Version < 1 || current.IsSystem || current.OwnerEntityID != nil {
			return errors.New("仅已发布的禁用实体可恢复")
		}
		plan := &DesignPlan{Allowed: true}
		if err := checkPreparedDesignStructure(tx, snapshot, plan, false); err != nil {
			return err
		}
		if !plan.Allowed {
			return fmt.Errorf("%w：%s", ErrEntityDesignInvalid, plan.Changes[0].Message)
		}
		if err := validatePublishRelations(tx, current, &snapshot.EntityDetail); err != nil {
			return err
		}
		if err := tx.Model(current).Updates(map[string]any{"status": model.EntityStatusPublished, "update_uid": uid, "update_time": time.Now()}).Error; err != nil {
			return err
		}
		return audit.Record(tx, current.TableName(), id, model.LogEventUpdate, "status", "2", "1", uid)
	})
}

// DeleteInitialDesign 删除从未发布且没有依赖、物理表的首版实体。
func DeleteInitialDesign(db *gorm.DB, uid, id, expected int64) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, id); err != nil {
			return err
		}
		var current model.Entity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, id).Error; err != nil {
			return err
		}
		if current.Status != model.EntityStatusDraft || current.Version != 0 || current.PublishedVersionID != nil || current.IsSystem || current.OwnerEntityID != nil {
			return errors.New("仅允许删除从未发布的独立实体草稿")
		}
		draft, err := GetDesignDraft(tx, id)
		if err != nil {
			return err
		}
		if draft != nil && draft.Revision != expected {
			return &DraftConflict{Current: *draft}
		}
		if draft == nil && expected != 0 {
			return ErrVersionConflict
		}
		var children []model.Entity
		if err := tx.Where("owner_entity_id = ?", id).Find(&children).Error; err != nil {
			return err
		}
		for _, child := range children {
			if err := LockEntityDesign(tx, child.ID); err != nil {
				return err
			}
			if err := removeUnpublishedOwnedSubtable(tx, id, child, uid); err != nil {
				return err
			}
		}
		if tx.Migrator().HasTable(EntityTableName(current.APIName)) {
			return errors.New("已有物理表，请先检查结构和数据归属")
		}
		var references []model.EntityRelation
		if err := tx.Where("target_entity_id = ? AND entity_id <> ?", id, id).Find(&references).Error; err != nil {
			return err
		}
		if len(references) > 0 {
			return fmt.Errorf("%w：实体 #%d 的关系 %s", ErrEntityInUse, references[0].EntityID, references[0].RelationName)
		}
		var flows []model.FlowDefinition
		if err := tx.Where("entity_id = ?", id).Find(&flows).Error; err != nil {
			return err
		}
		if len(flows) > 0 {
			return fmt.Errorf("%w：流程 %s", ErrEntityInUse, flows[0].Name)
		}
		var templates int64
		if err := tx.Model(&model.EntityTemplate{}).Where("source_entity_id = ?", id).Count(&templates).Error; err != nil {
			return err
		}
		if templates > 0 {
			return fmt.Errorf("%w：存在基于该实体的结构模板", ErrEntityInUse)
		}
		var otherDrafts []model.EntityDesignDraft
		if err := tx.Where("entity_id <> ?", id).Find(&otherDrafts).Error; err != nil {
			return err
		}
		for _, other := range otherDrafts {
			snapshot, err := decodeDesignSnapshot(other.DesignJSON)
			if err != nil {
				return err
			}
			for _, relation := range snapshot.Relations {
				if relation.TargetEntityID == id {
					return fmt.Errorf("%w：实体 %s 的设计草稿", ErrEntityInUse, snapshot.Entity.Name)
				}
			}
		}
		for _, resource := range []struct {
			model any
			label string
		}{
			{&model.EntityDesignVersion{}, "历史版本"},
			{&model.EntityAutomation{}, "自动化"},
			{&model.EntityView{}, "视图"},
			{&model.EntityMaintenanceTask{}, "维护任务"},
			{&model.EntitySerial{}, "编号计数"},
		} {
			var count int64
			if err := tx.Model(resource.model).Where("entity_id = ?", id).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return fmt.Errorf("%w：存在%s", ErrEntityInUse, resource.label)
			}
		}
		for _, owned := range []any{&model.EntityDesignDraft{}, &model.EntityFieldAcl{}, &model.EntityAcl{}, &model.EntityUniqueRule{}, &model.EntityRule{}, &model.EntityLayout{}, &model.EntityRelation{}, &model.EntityField{}} {
			if err := tx.Where("entity_id = ?", id).Delete(owned).Error; err != nil {
				return err
			}
		}
		var menus []model.Menu
		if err := tx.Where("target_type = ? AND target_id = ?", model.MenuTargetTypeEntity, id).Find(&menus).Error; err != nil {
			return err
		}
		actor := system.Actor{UID: uid, IsSuper: true}
		for _, menu := range menus {
			var buttons []model.Menu
			if err := tx.Where("parent_id = ? AND target_type = ?", menu.ID, model.MenuTargetTypeButton).Find(&buttons).Error; err != nil {
				return err
			}
			for _, button := range buttons {
				if err := system.DeleteMenu(tx, actor, button.ID); err != nil {
					return err
				}
			}
			if err := system.DeleteMenu(tx, actor, menu.ID); err != nil {
				return err
			}
		}
		if err := tx.Delete(&current).Error; err != nil {
			return err
		}
		return audit.Record(tx, current.TableName(), id, model.LogEventDelete, "name", current.Name, "", uid)
	})
}

// DiscardDesignRevision restores the currently published design into a new shared
// draft revision, invalidating stale clients while preserving all business rows.
func DiscardDesignRevision(db *gorm.DB, uid, id, expected int64) (*model.EntityDesignDraft, error) {
	var result *model.EntityDesignDraft
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, id); err != nil {
			return err
		}
		current, err := currentDesignSnapshot(tx, id)
		if err != nil {
			return err
		}
		if current.Entity.Status != model.EntityStatusPublished || current.Entity.PublishedVersionID == nil {
			return ErrVersionConflict
		}
		result, err = saveDesignDraft(tx, id, uid, expected, *current, "online")
		return err
	})
	return result, err
}

func renameInitialEntity(tx *gorm.DB, current *model.Entity, uid int64, name string) error {
	name = strings.TrimSpace(name)
	if err := IsValidAPIName(name); err != nil {
		return err
	}
	if len(EntityTableName(name)) > 63 {
		return errors.New("API Name 最多 53 个字符")
	}
	if current.Status != model.EntityStatusDraft || current.Version != 0 || current.IsSystem ||
		tx.Migrator().HasTable(EntityTableName(current.APIName)) {
		return ErrAPINameImmutable
	}
	if err := lockEntityAPIName(tx, name); err != nil {
		return err
	}
	var count int64
	if err := tx.Model(&model.Entity{}).Where("api_name = ? AND id <> ?", name, current.ID).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 || tx.Migrator().HasTable(EntityTableName(name)) {
		return ErrAPINameExists
	}
	var templates []model.EntityTemplate
	if err := tx.Find(&templates).Error; err != nil {
		return err
	}
	for _, template := range templates {
		definition, err := decodeEntityTemplateDefinition(template.DefinitionJSON)
		if err != nil {
			return err
		}
		for _, relation := range definition.Relations {
			if relation.TargetAPIName == current.APIName {
				return fmt.Errorf("%w：模板 %s 引用了该 API Name", ErrEntityInUse, template.Name)
			}
		}
	}
	before := current.APIName
	if err := tx.Model(current).Updates(map[string]any{"api_name": name, "update_uid": uid, "update_time": time.Now()}).Error; err != nil {
		return err
	}
	current.APIName = name
	return audit.Record(tx, current.TableName(), current.ID, model.LogEventUpdate, "api_name", before, name, uid)
}
