package entity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"time"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"

	"gorm.io/gorm"
)

// ErrDesignDraftRequired 表示实体已切换到草稿发布模式。
var ErrDesignDraftRequired = errors.New("实体已启用版本管理，请在设计草稿中修改后发布")

// DesignSnapshot 汇集可独立编辑、比较与发布的实体元数据。
type DesignSnapshot struct {
	EntityDetail
	Edits          map[string]designEdit    `json:"edits,omitempty"`
	FieldACLs      []model.EntityFieldAcl   `json:"field_acls"`
	UniqueRules    []model.EntityUniqueRule `json:"unique_rules"`
	OwnedSubtables []OwnedSubtableDesign    `json:"owned_subtables,omitempty"`
}

type designEdit struct {
	UID    int64     `json:"uid"`
	At     time.Time `json:"at"`
	Source string    `json:"source"`
}

// DraftConflict 在修订冲突时返回当前草稿供对照。
type DraftConflict struct {
	Current model.EntityDesignDraft
}

// Error 返回草稿冲突信息。
func (conflict *DraftConflict) Error() string {
	return "实体草稿已更新，请对照最新修订后再保存"
}

type publishDesignKey struct{}
type atomicDesignWriteKey struct{}

func applyingDesignSnapshot(tx *gorm.DB, id int64) *gorm.DB {
	tx = publishingDesign(tx, id)
	return tx.WithContext(context.WithValue(tx.Statement.Context, atomicDesignWriteKey{}, id))
}
func applyingCompleteDesign(tx *gorm.DB, id int64) bool {
	value, _ := tx.Statement.Context.Value(atomicDesignWriteKey{}).(int64)
	return value == id
}

func publishingDesign(tx *gorm.DB, id int64) *gorm.DB {
	return tx.WithContext(context.WithValue(tx.Statement.Context, publishDesignKey{}, id))
}

func lockLiveDesignWrite(tx *gorm.DB, id int64) error {
	if err := LockEntityDesign(tx, id); err != nil {
		return err
	}
	var current model.Entity
	if err := tx.Select("id", "published_version_id", "owner_entity_id").First(&current, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrEntityNotFound
		}
		return err
	}
	publishing, _ := tx.Statement.Context.Value(publishDesignKey{}).(int64)
	if publishing != id {
		draft, err := GetDesignDraft(tx, id)
		if err != nil {
			return err
		}
		if current.PublishedVersionID != nil || draft != nil || current.OwnerEntityID != nil {
			return ErrDesignDraftRequired
		}
	}
	return nil
}

func currentDesignSnapshot(tx *gorm.DB, id int64) (*DesignSnapshot, error) {
	detail, err := GetEntity(tx, id)
	if err != nil {
		return nil, err
	}
	detail.Rules, err = loadEntityRules(tx, id)
	if err != nil {
		return nil, err
	}
	snapshot := DesignSnapshot{EntityDetail: *detail}
	if err := tx.Where("entity_id = ?", id).Order("id").Find(&snapshot.FieldACLs).Error; err != nil {
		return nil, err
	}
	snapshot.UniqueRules, err = ListUniqueRules(tx, id)
	if err != nil {
		return nil, err
	}
	snapshot.OwnedSubtables, err = currentOwnedSubtables(tx, &snapshot)
	if err != nil {
		return nil, err
	}
	return &snapshot, nil
}

func designMetadata(snapshot *DesignSnapshot) (model.JSONObject, error) {
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	var metadata model.JSONObject
	if err := jsoncodec.Unmarshal(raw, &metadata); err != nil {
		return nil, err
	}
	return metadata, nil
}

// GetDesignDraft 只读取现有草稿，不自动创建版本。
func GetDesignDraft(db *gorm.DB, id int64) (*model.EntityDesignDraft, error) {
	var draft model.EntityDesignDraft
	err := db.Where("entity_id = ?", id).Take(&draft).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &draft, nil
}

// CheckDesignManager 验证系统私有实体的流程管理权限。
func CheckDesignManager(db *gorm.DB, id, uid int64, super bool) error {
	var current model.Entity
	if err := db.Select("id", "status", "is_system", "owner_entity_id").First(&current, id).Error; err != nil {
		return err
	}
	if current.OwnerEntityID != nil {
		if ownerDesignID(db) == *current.OwnerEntityID {
			return nil
		}
		return ErrNoPermission
	}
	if !current.IsSystem {
		return nil
	}
	var owners []model.FlowDefinition
	ownerStatus := model.FlowStatusPublished
	if current.Status == model.EntityStatusDraft {
		ownerStatus = model.FlowStatusDraft
	}
	if err := db.Select("id", "create_uid").Where("entity_id = ? AND form_mode = ? AND status = ?", id, model.FlowFormModeSelf, ownerStatus).Find(&owners).Error; err != nil {
		return err
	}
	if len(owners) != 1 || (!super && owners[0].CreateUID != uid) {
		return ErrNoPermission
	}
	return nil
}

// OpenDesignDraft 首次从实际发布状态生成基线，后续复用已存在的草稿。
func OpenDesignDraft(db *gorm.DB, id, uid int64) (*model.EntityDesignDraft, error) {
	return OpenManagedDesignDraft(db, id, uid, false)
}

// OpenManagedDesignDraft 对流程私有系统实体额外检查所属流程与管理权限。
func OpenManagedDesignDraft(db *gorm.DB, id, uid int64, super bool) (*model.EntityDesignDraft, error) {
	var result *model.EntityDesignDraft
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, id); err != nil {
			return err
		}
		existing, err := GetDesignDraft(tx, id)
		if err != nil {
			return err
		}
		snapshot, err := currentDesignSnapshot(tx, id)
		if err != nil {
			return err
		}
		current := snapshot.Entity
		if current.Status == model.EntityStatusOffline {
			return errors.New("请先启用实体后再编辑设计")
		}
		if err := CheckDesignManager(tx, id, uid, super); err != nil {
			return err
		}
		if existing != nil {
			result = existing
			return nil
		}
		metadata, err := designMetadata(snapshot)
		if err != nil {
			return err
		}
		if current.Status == model.EntityStatusDraft {
			if current.Version != 0 || current.PublishedVersionID != nil {
				return ErrVersionConflict
			}
			result = &model.EntityDesignDraft{EntityID: id, Revision: 1, Source: "initial", UpdateUID: uid, DesignJSON: metadata}
			if err := tx.Omit("BaseVersionID").Create(result).Error; err != nil {
				return err
			}
			return audit.Record(tx, result.TableName(), id, model.LogEventAdd, "revision", "", "1", uid)
		}
		if current.PublishedVersionID == nil {
			version := model.EntityDesignVersion{EntityID: id, VersionNo: current.Version, Source: "baseline", CreateUID: uid, DesignJSON: metadata}
			if err := tx.Create(&version).Error; err != nil {
				return err
			}
			if err := tx.Model(&model.Entity{}).Where("id = ?", id).UpdateColumn("published_version_id", version.ID).Error; err != nil {
				return err
			}
			if err := audit.Record(tx, current.TableName(), id, model.LogEventUpdate, "published_version_id", "", fmt.Sprint(version.ID), uid); err != nil {
				return err
			}
			current.PublishedVersionID = &version.ID
		}
		result = &model.EntityDesignDraft{EntityID: id, BaseVersionID: *current.PublishedVersionID, Revision: 1, Source: "online", UpdateUID: uid, DesignJSON: metadata}
		if err := tx.Create(result).Error; err != nil {
			return err
		}
		return audit.Record(tx, result.TableName(), id, model.LogEventAdd, "base_version_id", "", fmt.Sprint(result.BaseVersionID), uid)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// SaveDesignDraft 仅保存草稿元数据，不变更运行态实体及其物理表。
func SaveDesignDraft(db *gorm.DB, id, uid, expected int64, snapshot DesignSnapshot) (*model.EntityDesignDraft, error) {
	return saveDesignDraft(db, id, uid, expected, snapshot, "edit")
}

func draftMatchesEntity(current *model.Entity, draft *model.EntityDesignDraft) bool {
	if draft.BaseVersionID == 0 {
		return current.Status == model.EntityStatusDraft && current.Version == 0 && current.PublishedVersionID == nil
	}
	return current.Status == model.EntityStatusPublished && current.PublishedVersionID != nil && *current.PublishedVersionID == draft.BaseVersionID
}

func saveDesignDraft(db *gorm.DB, id, uid, expected int64, snapshot DesignSnapshot, source string) (*model.EntityDesignDraft, error) {
	if snapshot.Entity == nil || snapshot.Entity.ID != id || expected < 1 {
		return nil, errors.New("草稿实体或修订号无效")
	}
	var saved *model.EntityDesignDraft
	err := db.Transaction(func(tx *gorm.DB) error {
		targets := map[int64]bool{id: true}
		for _, relation := range snapshot.Relations {
			if relation.TargetEntityID > 0 {
				targets[relation.TargetEntityID] = true
			}
		}
		ids := make([]int64, 0, len(targets))
		for target := range targets {
			ids = append(ids, target)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for _, target := range ids {
			if err := LockEntityDesign(tx, target); err != nil {
				return err
			}
			if target != id {
				var count int64
				if err := tx.Model(&model.Entity{}).Where("id = ?", target).Count(&count).Error; err != nil {
					return err
				}
				if count == 0 {
					return ErrRelationTarget
				}
			}
		}
		draft, err := GetDesignDraft(tx, id)
		if err != nil {
			return err
		}
		if draft == nil {
			return errors.New("请先打开实体设计草稿")
		}
		if draft.Revision != expected {
			return &DraftConflict{Current: *draft}
		}
		var current model.Entity
		if err := tx.First(&current, id).Error; err != nil {
			return err
		}
		if current.OwnerEntityID != nil && ownerDesignID(tx) != *current.OwnerEntityID {
			return ErrNoPermission
		}
		if !draftMatchesEntity(&current, draft) {
			return ErrVersionConflict
		}
		if current.APIName != snapshot.Entity.APIName {
			if draft.BaseVersionID != 0 {
				return ErrAPINameImmutable
			}
			if err := renameInitialEntity(tx, &current, uid, snapshot.Entity.APIName); err != nil {
				return err
			}
		}
		// Lifecycle, ownership and version pointers belong to the server.
		candidate := snapshot.Entity
		current.Name, current.TitleField, current.Remark = candidate.Name, candidate.TitleField, candidate.Remark
		current.AclMode, current.AclUIDJSON, current.FieldAclEnabled = candidate.AclMode, candidate.AclUIDJSON, candidate.FieldAclEnabled
		current.LabelsJSON = candidate.LabelsJSON
		snapshot.Entity = &current
		prior, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		if err := saveOwnedSubtables(tx, uid, &current, prior, &snapshot, source); err != nil {
			return err
		}
		snapshot.Edits = prior.Edits
		if snapshot.Edits == nil {
			snapshot.Edits = make(map[string]designEdit)
		}
		draft.UpdateTime = time.Now()
		for _, change := range compareDesignSnapshots(prior, &snapshot) {
			snapshot.Edits[change.Key] = designEdit{UID: uid, At: draft.UpdateTime, Source: source}
		}
		next, err := designMetadata(&snapshot)
		if err != nil {
			return err
		}
		previous := draft.DesignJSON
		draft.DesignJSON = next
		draft.UpdateUID = uid
		draft.Revision++
		draft.Source = source
		write := tx.Model(&model.EntityDesignDraft{}).Where("entity_id = ? AND revision = ?", id, expected).
			Select("design_json", "revision", "source", "update_uid", "update_time").Updates(draft)
		if write.Error != nil {
			return write.Error
		}
		if write.RowsAffected != 1 {
			return ErrVersionConflict
		}
		for _, key := range []string{"entity", "fields", "relations", "layouts", "acls", "field_acls", "rules", "unique_rules", "owned_subtables"} {
			if sameJSONValue(previous[key], next[key]) {
				continue
			}
			before, err := json.Marshal(previous[key])
			if err != nil {
				return err
			}
			after, err := json.Marshal(next[key])
			if err != nil {
				return err
			}
			if err := audit.Record(tx, draft.TableName(), id, model.LogEventUpdate, key, string(before), string(after), uid); err != nil {
				return err
			}
		}
		saved = draft
		return nil
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

// ImportDesignDraft 按字段编码合并定义表格，仅写入已有草稿。
func ImportDesignDraft(db *gorm.DB, id, uid, expected int64, filename string, file io.Reader) (*model.EntityDesignDraft, error) {
	plan, err := loadDefinitionImportPlan(filename, file)
	if err != nil {
		return nil, err
	}
	draft, err := GetDesignDraft(db, id)
	if err != nil {
		return nil, err
	}
	if draft == nil {
		return nil, ErrDesignDraftRequired
	}
	if draft.Revision != expected {
		return nil, &DraftConflict{Current: *draft}
	}
	next, err := decodeDesignSnapshot(draft.DesignJSON)
	if err != nil {
		return nil, err
	}
	if next.Entity.APIName != plan.EntityAPIName {
		return nil, errors.New("导入实体编码与当前草稿不一致")
	}
	targets, err := resolveDefinitionTargets(db, plan)
	if err != nil {
		return nil, err
	}
	index := make(map[string]int)
	temporary := int64(-1)
	for position, field := range next.Fields {
		index[field.Field] = position
		if field.ID <= temporary {
			temporary = field.ID - 1
		}
	}
	for _, row := range plan.Fields {
		input := row.Input
		if position, exists := index[input.Field]; exists {
			field := &next.Fields[position]
			if field.IsSystem || field.Type != input.Type {
				return nil, ErrTypeImmutable
			}
			field.Label = input.Label
			continue
		}
		next.Fields = append(next.Fields, model.EntityField{
			ID: temporary, EntityID: id, Field: input.Field, Type: input.Type, Label: input.Label,
			Sort: input.Sort, ValidateJSON: input.ValidateJSON, OptionsJSON: input.OptionsJSON,
			PropsJSON: input.PropsJSON, DefaultSource: input.DefaultSource, Status: model.FieldStatusEnabled,
		})
		if input.Type == "lookup" || input.Type == "masterDetail" {
			rel := relationModel(id, temporary, input.Type, &RelationInput{
				TargetEntityID: targets[row.TargetAPIName], RelationName: input.Label,
			})
			rel.ID = temporary
			next.Relations = append(next.Relations, *rel)
		}
		temporary--
	}
	return saveDesignDraft(db, id, uid, expected, *next, "import")
}

// ListDesignVersions 按发布版本倒序列出不可变快照。
func ListDesignVersions(db *gorm.DB, id int64) ([]model.EntityDesignVersion, error) {
	var versions []model.EntityDesignVersion
	err := db.Where("entity_id = ?", id).Order("version_no DESC").Find(&versions).Error
	return versions, err
}
