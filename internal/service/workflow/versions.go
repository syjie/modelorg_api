package workflow

import (
	"errors"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func createDefinitionVersionTx(tx *gorm.DB, flowID, uid int64, source string, sourceVersionNo int) error {
	detail, err := GetDefinitionDetail(tx, flowID)
	if err != nil {
		return err
	}
	return saveVersionSnapshotTx(tx, detail, uid, source, sourceVersionNo)
}

func saveVersionSnapshotTx(tx *gorm.DB, detail *DefinitionDetail, uid int64, source string, sourceVersionNo int) error {
	flowID := detail.Definition.ID
	nextVersionNo := 1
	var latest model.FlowDesignVersion
	result := tx.Where("flow_id = ?", flowID).Order("version_no desc").Limit(1).Find(&latest)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		nextVersionNo = latest.VersionNo + 1
	}

	switch source {
	case model.FlowDesignVersionSourceCreate,
		model.FlowDesignVersionSourceSave,
		model.FlowDesignVersionSourcePublish,
		model.FlowDesignVersionSourceRollback:
	default:
		source = model.FlowDesignVersionSourceSave
	}
	version := model.FlowDesignVersion{
		FlowID:          flowID,
		VersionNo:       nextVersionNo,
		Source:          source,
		SourceVersionNo: sourceVersionNo,
		Name:            detail.Definition.Name,
		Icon:            detail.Definition.Icon,
		Description:     detail.Definition.Description,
		GroupID:         detail.Definition.GroupID,
		Type:            detail.Definition.Type,
		BgColor:         detail.Definition.BgColor,
		SettingsJSON:    nonNilMap(detail.Definition.SettingsJSON),
		FormJSON:        map[string]any(detail.FormJSON),
		FillJSON:        map[string]any(detail.FillJSON),
		FlowJSON:        []map[string]any(detail.FlowJSON),
		CreateUID:       uid,
	}
	if err := tx.Create(&version).Error; err != nil {
		return err
	}
	if source != model.FlowDesignVersionSourcePublish {
		return nil
	}
	if err := tx.Model(&model.FlowDefinition{}).Where("id = ?", flowID).
		UpdateColumn("published_version_id", version.ID).Error; err != nil {
		return err
	}
	var oldID int64
	if detail.Definition.PublishedVersionID != nil {
		oldID = *detail.Definition.PublishedVersionID
	}
	return auditUpdateTx(tx, model.FlowDefinition{}.TableName(), flowID, uid, []fieldChange{
		fieldChangeOf("published_version_id", oldID, version.ID),
	})
}

// ListDefinitionVersions 分页查询流程设计版本历史。
func ListDefinitionVersions(db *gorm.DB, flowID int64, page, limit int) (DefinitionVersionPage, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	var definitionCount int64
	if err := db.Model(&model.FlowDefinition{}).Where("id = ?", flowID).Count(&definitionCount).Error; err != nil {
		return DefinitionVersionPage{}, err
	}
	if definitionCount == 0 {
		return DefinitionVersionPage{}, ErrDefinitionNotFound
	}

	query := db.Model(&model.FlowDesignVersion{}).Where("flow_id = ?", flowID)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return DefinitionVersionPage{}, err
	}
	rows := make([]model.FlowDesignVersion, 0)
	if err := query.Order("version_no desc").
		Offset((page - 1) * limit).
		Limit(limit).
		Find(&rows).Error; err != nil {
		return DefinitionVersionPage{}, err
	}

	userIDs := make([]int64, 0, len(rows))
	seenUsers := make(map[int64]struct{}, len(rows))
	for _, row := range rows {
		if row.CreateUID <= 0 {
			continue
		}
		if _, ok := seenUsers[row.CreateUID]; ok {
			continue
		}
		seenUsers[row.CreateUID] = struct{}{}
		userIDs = append(userIDs, row.CreateUID)
	}
	userNames := make(map[int64]string, len(userIDs))
	if len(userIDs) > 0 {
		var users []model.User
		if err := db.Select("id", "username", "nickname").
			Where("id IN ?", userIDs).
			Find(&users).Error; err != nil {
			return DefinitionVersionPage{}, err
		}
		for _, user := range users {
			name := user.Nickname
			if name == "" {
				name = user.Username
			}
			userNames[user.ID] = name
		}
	}

	list := make([]DefinitionVersionDTO, 0, len(rows))
	for _, row := range rows {
		list = append(list, definitionVersionDTO(row, userNames[row.CreateUID]))
	}
	return DefinitionVersionPage{Total: total, List: list}, nil
}

// GetDefinitionVersion 读取指定流程设计版本的完整快照。
func GetDefinitionVersion(db *gorm.DB, flowID, versionID int64) (*DefinitionVersionDetail, error) {
	var row model.FlowDesignVersion
	if err := db.Where("id = ? AND flow_id = ?", versionID, flowID).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDefinitionVersionNotFound
		}
		return nil, err
	}
	creatorName := ""
	if row.CreateUID > 0 {
		var user model.User
		if err := db.Select("id", "username", "nickname").First(&user, row.CreateUID).Error; err == nil {
			creatorName = user.Nickname
			if creatorName == "" {
				creatorName = user.Username
			}
		}
	}
	detail := DefinitionVersionDetail{
		DefinitionVersionDTO: definitionVersionDTO(row, creatorName),
		SettingsJSON:         JSONMap(nonNilMap(row.SettingsJSON)),
		FormJSON:             JSONMap(nonNilMap(row.FormJSON)),
		FillJSON:             JSONMap(nonNilMap(row.FillJSON)),
		FlowJSON:             JSONList(normalizeFlowJSONForOutput(nonNilFlowJSON(row.FlowJSON))),
	}
	return &detail, nil
}

// RollbackDefinitionVersion 将流程恢复到指定历史版本；恢复动作产生新的历史版本，不覆盖旧记录。
func RollbackDefinitionVersion(db *gorm.DB, actor Actor, flowID, versionID int64) (*DefinitionDetail, error) {
	var row model.FlowDesignVersion
	if err := db.Where("id = ? AND flow_id = ?", versionID, flowID).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDefinitionVersionNotFound
		}
		return nil, err
	}
	name := row.Name
	icon := row.Icon
	description := row.Description
	groupID := row.GroupID
	flowType := row.Type
	bgColor := row.BgColor
	settings := nonNilMap(row.SettingsJSON)
	return saveDefinitionDesign(
		db,
		actor,
		flowID,
		SaveDefinitionDesignInput{
			Name:         &name,
			Icon:         &icon,
			Description:  &description,
			GroupID:      &groupID,
			Type:         &flowType,
			BgColor:      &bgColor,
			SettingsJSON: &settings,
			FormJSON:     JSONMap(nonNilMap(row.FormJSON)),
			FillJSON:     JSONMap(nonNilMap(row.FillJSON)),
			FlowJSON:     JSONList(nonNilFlowJSON(row.FlowJSON)),
		},
		model.FlowDesignVersionSourceRollback,
		row.VersionNo,
	)
}

func definitionVersionDTO(row model.FlowDesignVersion, creatorName string) DefinitionVersionDTO {
	return DefinitionVersionDTO{
		ID:              row.ID,
		FlowID:          row.FlowID,
		VersionNo:       row.VersionNo,
		Source:          row.Source,
		SourceVersionNo: row.SourceVersionNo,
		Name:            row.Name,
		Icon:            row.Icon,
		Description:     row.Description,
		GroupID:         row.GroupID,
		Type:            row.Type,
		BgColor:         row.BgColor,
		CreateUID:       row.CreateUID,
		CreatorName:     creatorName,
		CreateTime:      row.CreateTime,
	}
}

func nonNilMap(value map[string]any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	return value
}

func nonNilFlowJSON(value []map[string]any) []map[string]any {
	if value == nil {
		return []map[string]any{}
	}
	return value
}
