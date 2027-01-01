package workflow

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

// CreateDefinition 创建流程定义（reference 引用已发布实体 / self 创建并发布私有实体）。
func CreateDefinition(db *gorm.DB, actor Actor, in CreateDefinitionInput) (*DefinitionCreateResult, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, ErrDefinitionNameRequired
	}
	if utf8.RuneCountInString(name) > 64 {
		return nil, ErrDefinitionNameTooLong
	}
	apiName := strings.TrimSpace(in.APIName)
	if in.FormMode != model.FlowFormModeReference && in.FormMode != model.FlowFormModeSelf {
		return nil, ErrDefinitionFormModeInvalid
	}
	if apiName != "" && !flowAPINameRE.MatchString(apiName) {
		return nil, ErrDefinitionAPINameInvalid
	}
	if in.FormMode == model.FlowFormModeReference && in.EntityID <= 0 {
		return nil, ErrDefinitionEntityRequired
	}
	icon := strings.TrimSpace(in.Icon)
	if utf8.RuneCountInString(icon) > 64 {
		return nil, fmt.Errorf("流程图标不能超过 64 个字符")
	}
	kind, bgColor, err := normalizeDefinitionCreateMeta(in.GroupID, in.Type, in.BgColor)
	if err != nil {
		return nil, err
	}

	var formJSON map[string]any
	hasFormJSON := in.FormJSON != nil
	if hasFormJSON {
		formJSON, err = normalizeFormJSON(in.FormJSON)
		if err != nil {
			return nil, err
		}
	}
	var fillJSON map[string]any
	hasFillJSON := in.FillJSON != nil
	if hasFillJSON {
		cfg := NormalizeFillConfig(in.FillJSON)
		if err := ValidateFillConfig(cfg); err != nil {
			return nil, err
		}
		fillJSON, err = fillConfigToMap(cfg)
		if err != nil {
			return nil, err
		}
	}
	var flowJSON []map[string]any
	hasFlowJSON := in.FlowJSON != nil
	var legacyNodes []FlowNodeDTO
	if kind == model.FlowKindNormal {
		// 普通单不走审批引擎，允许无流程节点；传入的 flow_json 仅作为元数据保留。
		hasFlowJSON = true
		if in.FlowJSON != nil && len(in.FlowJSON) > 0 {
			flowJSON, err = normalizeFlowJSON(in.FlowJSON)
			if err != nil {
				return nil, err
			}
		} else {
			flowJSON = []map[string]any{}
		}
	} else if hasFlowJSON {
		flowJSON, err = normalizeFlowJSON(in.FlowJSON)
		if err != nil {
			return nil, err
		}
	} else {
		legacyNodes = in.Nodes
		if len(legacyNodes) == 0 {
			legacyNodes = DefaultNodes(actor.UID)
		}
		legacyNodes, err = normalizeNodes(legacyNodes)
		if err != nil {
			return nil, err
		}
		if err := ValidateNodes(legacyNodes); err != nil {
			return nil, err
		}
	}

	var def model.FlowDefinition
	var detail *entity.EntityDetail
	savedNodes := make([]FlowNodeDTO, 0)
	var flowNodeDTOs []FlowNodeDTO
	var effectiveFlowJSON []map[string]any
	var fieldTypes map[string]string

	err = db.Transaction(func(tx *gorm.DB) error {
		if apiName == "" {
			generated, err := generateFlowAPIName(tx)
			if err != nil {
				return err
			}
			apiName = generated
		} else {
			var count int64
			if err := tx.Model(&model.FlowDefinition{}).Where("api_name = ?", apiName).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return ErrDefinitionAPINameExists
			}
		}

		switch in.FormMode {
		case model.FlowFormModeReference:
			ed, err := entity.GetEntity(tx, in.EntityID)
			if err != nil {
				return err
			}
			if ed.Entity.Status != model.EntityStatusPublished || ed.Entity.OwnerEntityID != nil {
				return fmt.Errorf("%w：%s", entity.ErrEntityNotPublished, ed.Entity.Name)
			}
			detail = ed
			if hasFormJSON {
				specs, _, err := buildFormFieldSpecsForEntity(
					tx, detail.Entity.ID, formJSON,
				)
				if err != nil {
					return err
				}
				if err := entity.SyncReferenceFields(tx, actor.UID, detail.Entity.ID, entitySyncSpecs(specs)); err != nil {
					return err
				}
				fieldTypes = formFieldTypesFromSpecs(specs)
			} else {
				fieldTypes = formFieldTypesFromEntity(detail.Fields)
			}
		case model.FlowFormModeSelf:
			ed, specs, err := createPrivateEntityTx(tx, actor, name, hasFormJSON, formJSON, in.Fields, in.ManagedDesign)
			if err != nil {
				return err
			}
			detail = ed
			if hasFormJSON {
				fieldTypes = formFieldTypesFromSpecs(specs)
			} else {
				fieldTypes = formFieldTypesFromEntity(detail.Fields)
			}
		}

		if hasFlowJSON && kind != model.FlowKindNormal {
			if err := validateFlowJSON(flowJSON, fieldTypes); err != nil {
				return err
			}
			nodeDTOs, err := flowNodeDTOsFromFlowJSON(flowJSON)
			if err != nil {
				return err
			}
			if err := ValidateNodes(nodeDTOs); err != nil {
				return err
			}
			flowNodeDTOs = nodeDTOs
		}

		def = model.FlowDefinition{
			Name:         name,
			APIName:      apiName,
			FormMode:     in.FormMode,
			EntityID:     detail.Entity.ID,
			Status:       model.FlowStatusDraft,
			Version:      0,
			GroupID:      in.GroupID,
			Type:         kind,
			BgColor:      bgColor,
			Icon:         icon,
			Description:  in.Description,
			SettingsJSON: in.SettingsJSON,
			CreateUID:    actor.UID,
			UpdateUID:    actor.UID,
		}
		if hasFormJSON {
			def.FormJSON = formJSON
		}
		if hasFillJSON {
			def.FillJSON = fillJSON
		}
		if hasFlowJSON {
			def.FlowJSON = flowJSON
		}
		if err := tx.Create(&def).Error; err != nil {
			return err
		}
		if def.FormMode == model.FlowFormModeSelf && in.ManagedDesign {
			if _, err := entity.OpenManagedDesignDraft(tx, def.EntityID, actor.UID, actor.IsSuper); err != nil {
				return err
			}
		}
		if hasFormJSON {
			if err := validateFlowDesignDependencyCandidate(
				tx, def.ID, detail.Entity.ID, formJSON,
			); err != nil {
				return err
			}
			validation, err := entity.ValidateEntityDesign(
				tx, detail.Entity.ID, nil,
			)
			if err != nil {
				return err
			}
			if !validation.Valid {
				return flowDesignPublishError(validation)
			}
		}

		if hasFlowJSON && kind != model.FlowKindNormal {
			savedNodes, err = replaceFlowNodesTx(tx, def.ID, flowNodeDTOs)
			if err != nil {
				return err
			}
		} else {
			savedNodes, err = replaceFlowNodesTx(tx, def.ID, legacyNodes)
			if err != nil {
				return err
			}
		}

		if err := auditAddTx(tx, model.FlowDefinition{}.TableName(), def.ID, actor.UID, "definition", def.Name); err != nil {
			return err
		}
		nodesJSON, err := jsonText(savedNodes)
		if err != nil {
			return err
		}
		if err := auditAddTx(tx, model.FlowDefinition{}.TableName(), def.ID, actor.UID, "nodes", nodesJSON); err != nil {
			return err
		}
		if hasFormJSON {
			text, err := jsonText(formJSON)
			if err != nil {
				return err
			}
			if err := auditAddTx(tx, model.FlowDefinition{}.TableName(), def.ID, actor.UID, "form_json", text); err != nil {
				return err
			}
		}
		if hasFillJSON {
			text, err := jsonText(fillJSON)
			if err != nil {
				return err
			}
			if err := auditAddTx(tx, model.FlowDefinition{}.TableName(), def.ID, actor.UID, "fill_json", text); err != nil {
				return err
			}
		}
		if hasFlowJSON {
			text, err := jsonText(flowJSON)
			if err != nil {
				return err
			}
			if err := auditAddTx(tx, model.FlowDefinition{}.TableName(), def.ID, actor.UID, "flow_json", text); err != nil {
				return err
			}
			effectiveFlowJSON = flowJSON
		}
		if err := createDefinitionVersionTx(
			tx, def.ID, actor.UID, model.FlowDesignVersionSourceCreate, 0,
		); err != nil {
			return err
		}
		updatedDetail, err := entity.GetEntity(tx, detail.Entity.ID)
		if err != nil {
			return err
		}
		detail = updatedDetail
		return nil
	})
	if err != nil {
		return nil, err
	}

	effectiveFormJSON := formJSON
	if !hasFormJSON {
		effectiveFormJSON = formJSONFromEntity(detail)
	}
	effectiveFillJSON := fillJSON
	if !hasFillJSON {
		var err error
		effectiveFillJSON, err = fillConfigToMap(DefaultFillConfig())
		if err != nil {
			return nil, err
		}
	}
	if !hasFlowJSON {
		var err error
		effectiveFlowJSON, err = normalizeFlowJSON(flowJSONFromNodes(savedNodes))
		if err != nil {
			return nil, err
		}
	}
	defDTO := definitionDTOFromModel(&def)
	defDTO.FormJSON = JSONMap(effectiveFormJSON)
	defDTO.FillJSON = JSONMap(effectiveFillJSON)
	defDTO.FlowJSON = effectiveFlowJSON
	return &DefinitionCreateResult{
		Definition: defDTO,
		FormJSON:   JSONMap(effectiveFormJSON),
		FillJSON:   JSONMap(effectiveFillJSON),
		FlowJSON:   effectiveFlowJSON,
		Entity:     detail.Entity,
		Fields:     nonNilFields(detail.Fields),
		Nodes:      savedNodes,
	}, nil
}

func createPrivateEntityTx(
	tx *gorm.DB,
	actor Actor,
	flowName string,
	hasFormJSON bool,
	formJSON map[string]any,
	fields []entity.FieldInput,
	managedDesign bool,
) (*entity.EntityDetail, []FormFieldSpec, error) {
	var e *model.Entity
	var err error
	for attempt := 0; attempt < generatedAPINameRetries; attempt++ {
		entityAPIName, genErr := generateRandomAPIName("flow_private_")
		if genErr != nil {
			return nil, nil, genErr
		}
		e, err = entity.CreateEntity(tx, actor.UID, entity.CreateInput{
			Name:     truncateRunes(flowName, 64),
			APIName:  entityAPIName,
			AclMode:  model.AclModeAll,
			IsSystem: true,
			Remark:   "流程私有表单",
		})
		if err == nil {
			break
		}
		if !errors.Is(err, entity.ErrAPINameExists) {
			return nil, nil, err
		}
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%w：%v", ErrDefinitionAPINameGenerationFailed, err)
	}
	if err := auditAddTx(tx, model.Entity{}.TableName(), e.ID, actor.UID, "entity", e.Name); err != nil {
		return nil, nil, err
	}
	var specs []FormFieldSpec
	if hasFormJSON {
		specs, _, err = buildFormFieldSpecsForEntity(tx, e.ID, formJSON)
		if err != nil {
			return nil, nil, err
		}
		if err := entity.SyncFields(tx, actor.UID, e.ID, entitySyncSpecs(specs)); err != nil {
			return nil, nil, err
		}
	} else {
		for _, f := range fields {
			if (f.Type == "lookup" || f.Type == "masterDetail") && f.Relation == nil {
				return nil, nil, fmt.Errorf("字段 %s：%w", f.Field, entity.ErrRelationRequired)
			}
			if _, err := entity.AddField(tx, nil, actor.UID, e.ID, f); err != nil {
				return nil, nil, err
			}
		}
	}
	if !managedDesign {
		if _, err := entity.PublishEntity(tx, nil, actor.UID, e.ID, false); err != nil {
			return nil, nil, err
		}
	}
	detail, err := entity.GetEntity(tx, e.ID)
	if err != nil {
		return nil, nil, err
	}
	return detail, specs, nil
}

const generatedAPINameRetries = 5

func generateFlowAPIName(tx *gorm.DB) (string, error) {
	for attempt := 0; attempt < generatedAPINameRetries; attempt++ {
		apiName, err := generateRandomAPIName("flow_")
		if err != nil {
			return "", err
		}
		var count int64
		if err := tx.Model(&model.FlowDefinition{}).Where("api_name = ?", apiName).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return apiName, nil
		}
	}
	return "", ErrDefinitionAPINameGenerationFailed
}

func generateRandomAPIName(prefix string) (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("%w：%v", ErrDefinitionAPINameGenerationFailed, err)
	}
	return prefix + hex.EncodeToString(buf[:]), nil
}

type flowNodeCountRow struct {
	FlowID    int64 `gorm:"column:flow_id"`
	NodeCount int64 `gorm:"column:node_count"`
}

// ListDefinitions 流程定义分页列表（含实体名与节点数）。
func ListDefinitions(db *gorm.DB, query DefinitionListQuery) (FlowDefinitionPage, error) {
	page := query.Page
	limit := query.Limit
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	if query.Status < -1 || query.Status > model.FlowStatusOffline {
		return FlowDefinitionPage{}, ErrInvalidQuery
	}

	q := db.Model(&model.FlowDefinition{})
	if kw := strings.TrimSpace(query.Keyword); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("name ILIKE ? OR api_name ILIKE ?", like, like)
	}
	if query.PublishedOnly {
		q = q.Where("status = ?", model.FlowStatusPublished)
		q = q.Where("entity_id IN (?)", db.Model(&model.Entity{}).
			Select("id").
			Where("status = ?", model.EntityStatusPublished))
	}
	if query.RestrictIDs {
		if len(query.AllowedIDs) == 0 {
			return FlowDefinitionPage{Total: 0, List: []FlowDefinitionListItem{}}, nil
		}
		q = q.Where("id IN ?", query.AllowedIDs)
	}
	if query.Status >= 0 {
		q = q.Where("status = ?", query.Status)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return FlowDefinitionPage{}, err
	}
	var rows []model.FlowDefinition
	if err := q.Order("id desc").Offset((page - 1) * limit).Limit(limit).Find(&rows).Error; err != nil {
		return FlowDefinitionPage{}, err
	}
	list := make([]FlowDefinitionListItem, 0, len(rows))
	if len(rows) == 0 {
		return FlowDefinitionPage{Total: total, List: list}, nil
	}

	entityIDs := make([]int64, 0, len(rows))
	flowIDs := make([]int64, 0, len(rows))
	seenEntity := make(map[int64]struct{}, len(rows))
	for _, r := range rows {
		flowIDs = append(flowIDs, r.ID)
		if _, ok := seenEntity[r.EntityID]; !ok {
			seenEntity[r.EntityID] = struct{}{}
			entityIDs = append(entityIDs, r.EntityID)
		}
	}
	var entities []model.Entity
	if err := db.Model(&model.Entity{}).Where("id IN ?", entityIDs).Find(&entities).Error; err != nil {
		return FlowDefinitionPage{}, err
	}
	entityNames := make(map[int64]string, len(entities))
	for _, e := range entities {
		entityNames[e.ID] = e.Name
	}
	var countRows []flowNodeCountRow
	if err := db.Model(&model.FlowNode{}).
		Select("flow_id, COUNT(*) AS node_count").
		Where("flow_id IN ?", flowIDs).
		Group("flow_id").
		Scan(&countRows).Error; err != nil {
		return FlowDefinitionPage{}, err
	}
	nodeCounts := make(map[int64]int64, len(countRows))
	for _, c := range countRows {
		nodeCounts[c.FlowID] = c.NodeCount
	}
	for _, r := range rows {
		list = append(list, FlowDefinitionListItem{
			FlowDefinitionDTO: definitionDTOFromModel(&r),
			EntityName:        entityNames[r.EntityID],
			NodeCount:         nodeCounts[r.ID],
		})
	}
	return FlowDefinitionPage{Total: total, List: list}, nil
}

// GetDefinitionDetail 流程定义详情（定义 + 实体 + 字段 + 节点 + 布局）。
func GetDefinitionDetail(db *gorm.DB, id int64) (*DefinitionDetail, error) {
	def, err := loadDefinitionByID(db, id)
	if err != nil {
		return nil, err
	}
	nodes, err := loadFlowNodes(db, id)
	if err != nil {
		return nil, err
	}
	ed, err := entity.GetEntity(db, def.EntityID)
	if err != nil {
		return nil, err
	}
	formJSON, err := effectiveFormJSONForDefinition(def, ed)
	if err != nil {
		return nil, err
	}
	fillJSON, err := fillConfigToMap(fillConfigForDefinition(def))
	if err != nil {
		return nil, err
	}
	flowJSON := effectiveFlowJSON(def, nodes)
	dto := definitionDTOFromModel(def)
	dto.FormJSON = JSONMap(formJSON)
	dto.FillJSON = JSONMap(fillJSON)
	dto.FlowJSON = flowJSON
	return &DefinitionDetail{
		Definition: dto,
		FormJSON:   JSONMap(formJSON),
		FillJSON:   JSONMap(fillJSON),
		FlowJSON:   flowJSON,
		Entity:     ed.Entity,
		Fields:     nonNilFields(ed.Fields),
		Relations:  nonNilRelations(ed.Relations),
		Nodes:      nodes,
		Layouts:    nonNilLayouts(ed.Layouts),
	}, nil
}

// UpdateDefinition 更新流程基础信息（名称/图标/描述/设置）。
func UpdateDefinition(db *gorm.DB, actor Actor, id int64, in UpdateDefinitionInput) (*FlowDefinitionDTO, error) {
	var result *model.FlowDefinition
	err := db.Transaction(func(tx *gorm.DB) error {
		def, err := lockDefinitionByID(tx, id)
		if err != nil {
			return err
		}
		if err := requireDefinitionManage(def, actor); err != nil {
			return err
		}
		if def.Status == model.FlowStatusPublished {
			return ErrDefinitionDesignImmutable
		}
		if err := guardSharedFlowDraft(tx, id); err != nil {
			return err
		}
		updates := make(map[string]any)
		var changes []fieldChange

		if in.Name != nil {
			name := strings.TrimSpace(*in.Name)
			if name == "" {
				return ErrDefinitionNameRequired
			}
			if utf8.RuneCountInString(name) > 64 {
				return ErrDefinitionNameTooLong
			}
			if name != def.Name {
				updates["name"] = name
				changes = append(changes, fieldChange{Field: "name", Old: def.Name, New: name})
			}
		}
		if in.Icon != nil {
			icon := strings.TrimSpace(*in.Icon)
			if utf8.RuneCountInString(icon) > 64 {
				return fmt.Errorf("流程图标不能超过 64 个字符")
			}
			if icon != def.Icon {
				updates["icon"] = icon
				changes = append(changes, fieldChange{Field: "icon", Old: def.Icon, New: icon})
			}
		}
		if description := preferredDescription(in.Description, in.Desc); description != nil && *description != def.Description {
			updates["description"] = *description
			changes = append(changes, fieldChange{Field: "description", Old: def.Description, New: *description})
		}
		if in.GroupID != nil {
			if *in.GroupID < 0 {
				return ErrDefinitionGroupInvalid
			}
			if *in.GroupID != def.GroupID {
				updates["group_id"] = *in.GroupID
				changes = append(changes, fieldChangeOf("group_id", def.GroupID, *in.GroupID))
			}
		}
		if in.Type != nil {
			if *in.Type != model.FlowKindNormal && *in.Type != model.FlowKindApproval {
				return ErrDefinitionKindInvalid
			}
			if *in.Type != def.Type {
				if def.Status == model.FlowStatusPublished {
					return ErrDefinitionDesignImmutable
				}
				updates["type"] = *in.Type
				changes = append(changes, fieldChangeOf("type", def.Type, *in.Type))
			}
		}
		if in.BgColor != nil {
			bgColor, err := normalizeDefinitionBgColor(*in.BgColor)
			if err != nil {
				return err
			}
			if bgColor != def.BgColor {
				updates["bg_color"] = bgColor
				changes = append(changes, fieldChangeOf("bg_color", def.BgColor, bgColor))
			}
		}
		if in.SettingsJSON != nil {
			newText, err := jsonText(*in.SettingsJSON)
			if err != nil {
				return err
			}
			oldText := ""
			if def.SettingsJSON != nil {
				oldText, err = jsonText(def.SettingsJSON)
				if err != nil {
					return err
				}
			}
			if newText != oldText {
				updates["settings_json"] = newText
				changes = append(changes, fieldChange{Field: "settings_json", Old: oldText, New: newText})
			}
		}
		if len(updates) == 0 {
			result = def
			return nil
		}
		updates["update_uid"] = actor.UID
		updates["update_time"] = time.Now()
		if err := tx.Model(&model.FlowDefinition{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		if err := auditUpdateTx(tx, model.FlowDefinition{}.TableName(), id, actor.UID, changes); err != nil {
			return err
		}
		if err := createDefinitionVersionTx(
			tx, id, actor.UID, model.FlowDesignVersionSourceSave, 0,
		); err != nil {
			return err
		}
		updated, err := loadDefinitionByID(tx, id)
		if err != nil {
			return err
		}
		result = updated
		return nil
	})
	if err != nil {
		return nil, err
	}
	dto := definitionDTOFromModel(result)
	return &dto, nil
}

// SaveDefinitionNodes 全量替换流程节点（草稿或下架态可改）。
func SaveDefinitionNodes(db *gorm.DB, actor Actor, flowID int64, nodes []FlowNodeDTO) ([]FlowNodeDTO, error) {
	nodes, err := normalizeNodes(nodes)
	if err != nil {
		return nil, err
	}
	if err := ValidateNodes(nodes); err != nil {
		return nil, err
	}
	var saved []FlowNodeDTO
	err = db.Transaction(func(tx *gorm.DB) error {
		def, err := lockDefinitionByID(tx, flowID)
		if err != nil {
			return err
		}
		if err := requireDefinitionManage(def, actor); err != nil {
			return err
		}
		if def.Status == model.FlowStatusPublished {
			return ErrDefinitionNodesImmutable
		}
		if err := guardSharedFlowDraft(tx, flowID); err != nil {
			return err
		}
		if def.Status != model.FlowStatusDraft && def.Status != model.FlowStatusOffline {
			return ErrDefinitionStatusConflict
		}
		oldNodes, err := loadFlowNodes(tx, flowID)
		if err != nil {
			return err
		}
		nodes, err = reconcileFlowNodes(oldNodes, nodes)
		if err != nil {
			return err
		}
		if err := ValidateNodes(nodes); err != nil {
			return err
		}
		oldNodeContent, err := canonicalFlowNodeContentText(oldNodes)
		if err != nil {
			return err
		}
		newNodeContent, err := canonicalFlowNodeContentText(nodes)
		if err != nil {
			return err
		}
		saved = oldNodes
		if oldNodeContent == newNodeContent {
			return nil
		}
		saved, err = replaceFlowNodesTx(tx, flowID, nodes)
		if err != nil {
			return err
		}
		flowJSON, err := normalizeFlowJSON(flowJSONFromNodes(saved))
		if err != nil {
			return err
		}
		flowJSON = stripFlowNodeRuntimeFields(flowJSON)
		flowJSON = mergeFlowJSONMetadata(flowJSON, def.FlowJSON)
		flowJSONText, err := jsonText(flowJSON)
		if err != nil {
			return err
		}
		oldFlowJSONText, err := canonicalDesignFlowText(def, oldNodes)
		if err != nil {
			return err
		}
		flowJSONChanged := oldFlowJSONText != flowJSONText
		updates := map[string]any{
			"flow_json":   flowJSONText,
			"update_uid":  actor.UID,
			"update_time": time.Now(),
		}
		if err := tx.Model(&model.FlowDefinition{}).Where("id = ?", flowID).Updates(updates).Error; err != nil {
			return err
		}
		if err := audit.Record(tx, model.FlowDefinition{}.TableName(), flowID, model.LogEventUpdate, "nodes", oldNodeContent, newNodeContent, actor.UID); err != nil {
			return err
		}
		if flowJSONChanged {
			if err := audit.Record(tx, model.FlowDefinition{}.TableName(), flowID, model.LogEventUpdate, "flow_json", oldFlowJSONText, flowJSONText, actor.UID); err != nil {
				return err
			}
		}
		if err := createDefinitionVersionTx(
			tx, flowID, actor.UID, model.FlowDesignVersionSourceSave, 0,
		); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

// SaveDefinitionDesign 统一保存流程设计（基础信息 + form_json/fill_json/flow_json）。
func SaveDefinitionDesign(db *gorm.DB, actor Actor, id int64, in SaveDefinitionDesignInput) (*DefinitionDetail, error) {
	return saveDefinitionDesign(db, actor, id, in, model.FlowDesignVersionSourceSave, 0)
}

func saveDefinitionDesign(
	db *gorm.DB,
	actor Actor,
	id int64,
	in SaveDefinitionDesignInput,
	versionSource string,
	sourceVersionNo int,
) (*DefinitionDetail, error) {
	err := db.Transaction(func(tx *gorm.DB) error {
		def, err := lockDefinitionByID(tx, id)
		if err != nil {
			return err
		}
		if err := requireDefinitionManage(def, actor); err != nil {
			return err
		}
		releasing := versionSource == draftReleaseSource
		if !releasing && def.Status == model.FlowStatusPublished {
			return ErrDefinitionDesignImmutable
		}
		if !releasing {
			if err := guardSharedFlowDraft(tx, id); err != nil {
				return err
			}
		}
		if !releasing && def.Status != model.FlowStatusDraft && def.Status != model.FlowStatusOffline {
			return ErrDefinitionStatusConflict
		}
		if err := entity.LockEntityDesign(tx, def.EntityID); err != nil {
			return err
		}

		updates := make(map[string]any)
		changes := make([]fieldChange, 0)
		var candidateForm map[string]any

		if in.Name != nil {
			name := strings.TrimSpace(*in.Name)
			if name == "" {
				return ErrDefinitionNameRequired
			}
			if utf8.RuneCountInString(name) > 64 {
				return ErrDefinitionNameTooLong
			}
			if name != def.Name {
				updates["name"] = name
				changes = append(changes, fieldChange{Field: "name", Old: def.Name, New: name})
			}
		}
		if in.Icon != nil {
			icon := strings.TrimSpace(*in.Icon)
			if utf8.RuneCountInString(icon) > 64 {
				return fmt.Errorf("流程图标不能超过 64 个字符")
			}
			if icon != def.Icon {
				updates["icon"] = icon
				changes = append(changes, fieldChange{Field: "icon", Old: def.Icon, New: icon})
			}
		}
		if description := preferredDescription(in.Description, in.Desc); description != nil && *description != def.Description {
			updates["description"] = *description
			changes = append(changes, fieldChange{Field: "description", Old: def.Description, New: *description})
		}
		if in.GroupID != nil {
			if *in.GroupID < 0 {
				return ErrDefinitionGroupInvalid
			}
			if *in.GroupID != def.GroupID {
				updates["group_id"] = *in.GroupID
				changes = append(changes, fieldChangeOf("group_id", def.GroupID, *in.GroupID))
			}
		}
		targetType := def.Type
		if in.Type != nil {
			if *in.Type != model.FlowKindNormal && *in.Type != model.FlowKindApproval {
				return ErrDefinitionKindInvalid
			}
			targetType = *in.Type
			if *in.Type != def.Type {
				updates["type"] = *in.Type
				changes = append(changes, fieldChangeOf("type", def.Type, *in.Type))
			}
		}
		if in.BgColor != nil {
			bgColor, err := normalizeDefinitionBgColor(*in.BgColor)
			if err != nil {
				return err
			}
			if bgColor != def.BgColor {
				updates["bg_color"] = bgColor
				changes = append(changes, fieldChangeOf("bg_color", def.BgColor, bgColor))
			}
		}
		if in.SettingsJSON != nil {
			newText, err := jsonText(*in.SettingsJSON)
			if err != nil {
				return err
			}
			oldText := ""
			if def.SettingsJSON != nil {
				oldText, err = jsonText(def.SettingsJSON)
				if err != nil {
					return err
				}
			}
			if newText != oldText {
				updates["settings_json"] = newText
				changes = append(changes, fieldChange{Field: "settings_json", Old: oldText, New: newText})
			}
		}

		ed, err := entity.GetEntity(tx, def.EntityID)
		if err != nil {
			return err
		}

		var fieldTypes map[string]string
		if in.FormJSON != nil {
			normalized, err := normalizeFormJSON(in.FormJSON)
			if err != nil {
				return err
			}
			candidateForm = normalized
			specs, _, err := buildFormFieldSpecsForEntity(
				tx, def.EntityID, normalized,
			)
			if err != nil {
				return err
			}
			syncSpecs := entitySyncSpecs(specs)
			if releasing {
				if err := entity.ValidateFlowBindings(tx, def.EntityID, syncSpecs); err != nil {
					return err
				}
			} else if def.FormMode == model.FlowFormModeReference {
				if err := entity.SyncReferenceFields(tx, actor.UID, def.EntityID, syncSpecs); err != nil {
					return err
				}
			} else if ed.Entity.Status == model.EntityStatusDraft {
				if err := entity.SyncInitialFlowFields(tx, actor.UID, def.EntityID, syncSpecs); err != nil {
					return err
				}
			} else {
				if err := entity.SyncFields(tx, actor.UID, def.EntityID, syncSpecs); err != nil {
					return err
				}
			}
			fieldTypes = formFieldTypesFromSpecs(specs)
			text, err := jsonText(normalized)
			if err != nil {
				return err
			}
			oldText, err := jsonTextOrEmpty(def.FormJSON)
			if err != nil {
				return err
			}
			if text != oldText {
				updates["form_json"] = text
				changes = append(changes, fieldChange{Field: "form_json", Old: oldText, New: text})
			}
		} else if len(def.FormJSON) > 0 {
			normalized, err := normalizeFormJSON(def.FormJSON)
			if err != nil {
				return err
			}
			specs, _, err := buildFormFieldSpecsForEntity(
				tx, def.EntityID, normalized,
			)
			if err != nil {
				return err
			}
			fieldTypes = formFieldTypesFromSpecs(specs)
		} else {
			fieldTypes = formFieldTypesFromEntity(ed.Fields)
		}

		if in.FillJSON != nil {
			cfg := NormalizeFillConfig(in.FillJSON)
			if err := ValidateFillConfig(cfg); err != nil {
				return err
			}
			normalized, err := fillConfigToMap(cfg)
			if err != nil {
				return err
			}
			text, err := jsonText(normalized)
			if err != nil {
				return err
			}
			oldText, err := jsonTextOrEmpty(def.FillJSON)
			if err != nil {
				return err
			}
			if text != oldText {
				updates["fill_json"] = text
				changes = append(changes, fieldChange{Field: "fill_json", Old: oldText, New: text})
			}
		}

		if in.FlowJSON != nil {
			var normalized []map[string]any
			var nodeDTOs []FlowNodeDTO
			if targetType == model.FlowKindNormal {
				if len(in.FlowJSON) > 0 {
					normalized, err = normalizeFlowJSON(in.FlowJSON)
					if err != nil {
						return err
					}
				} else {
					normalized = []map[string]any{}
				}
			} else {
				normalized, err = normalizeFlowJSON(in.FlowJSON)
				if err != nil {
					return err
				}
			}
			normalized = stripFlowNodeRuntimeFields(normalized)
			if targetType != model.FlowKindNormal {
				if err := validateFlowJSON(normalized, fieldTypes); err != nil {
					return err
				}
				nodeDTOs, err = flowNodeDTOsFromFlowJSON(normalized)
				if err != nil {
					return err
				}
				if err := ValidateNodes(nodeDTOs); err != nil {
					return err
				}
			}
			oldNodes, err := loadFlowNodes(tx, id)
			if err != nil {
				return err
			}
			if targetType != model.FlowKindNormal {
				nodeDTOs, err = reconcileFlowNodes(oldNodes, nodeDTOs)
				if err != nil {
					return err
				}
				if err := ValidateNodes(nodeDTOs); err != nil {
					return err
				}
			}
			oldFlowText, err := canonicalDesignFlowText(def, oldNodes)
			if err != nil {
				return err
			}
			newFlowText, err := jsonText(normalized)
			if err != nil {
				return err
			}
			if newFlowText != oldFlowText {
				updates["flow_json"] = newFlowText
				changes = append(changes, fieldChange{Field: "flow_json", Old: oldFlowText, New: newFlowText})
			}
			oldNodeContent, err := canonicalFlowNodeContentText(oldNodes)
			if err != nil {
				return err
			}
			newNodeContent, err := canonicalFlowNodeContentText(nodeDTOs)
			if err != nil {
				return err
			}
			if oldNodeContent != newNodeContent {
				if _, err := replaceFlowNodesTx(tx, id, nodeDTOs); err != nil {
					return err
				}
				changes = append(changes, fieldChange{Field: "nodes", Old: oldNodeContent, New: newNodeContent})
			}
		} else if in.FormJSON != nil {
			if targetType != model.FlowKindNormal {
				var existing []map[string]any
				if len(def.FlowJSON) > 0 {
					normalized, err := normalizeFlowJSON(def.FlowJSON)
					if err != nil {
						return err
					}
					existing = normalized
				} else {
					nodes, err := loadFlowNodes(tx, id)
					if err != nil {
						return err
					}
					if len(nodes) > 0 {
						existing = flowJSONFromNodes(nodes)
					}
				}
				if len(existing) > 0 {
					if err := validateFlowJSON(existing, fieldTypes); err != nil {
						return err
					}
				}
			}
		}

		if in.FormJSON != nil {
			if err := validateFlowDesignDependencyCandidate(
				tx, id, def.EntityID, candidateForm,
			); err != nil {
				return err
			}
		}
		updates["update_uid"] = actor.UID
		updates["update_time"] = time.Now()
		if err := tx.Model(&model.FlowDefinition{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		if in.FormJSON != nil {
			validation, err := entity.ValidateEntityDesign(
				tx, def.EntityID, nil,
			)
			if err != nil {
				return err
			}
			if !validation.Valid {
				return flowDesignPublishError(validation)
			}
		}
		if err := auditUpdateTx(tx, model.FlowDefinition{}.TableName(), id, actor.UID, changes); err != nil {
			return err
		}
		if !releasing && shouldCreateDefinitionVersion(len(changes), versionSource) {
			if err := createDefinitionVersionTx(tx, id, actor.UID, versionSource, sourceVersionNo); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return GetDefinitionDetail(db, id)
}

func validateFlowDesignDependencyCandidate(
	tx *gorm.DB,
	definitionID, entityID int64,
	form map[string]any,
) error {
	specs, _, err := buildFormFieldSpecsForEntity(tx, entityID, form)
	if err != nil {
		return err
	}
	detail, err := entity.GetEntity(tx, entityID)
	if err != nil {
		return err
	}
	issues := formRulesValidationIssues(form, specs)
	issues = append(issues, formFormulasValidationIssuesForDefinition(
		tx, definitionID, form, specs, detail,
	)...)
	result := design.NormalizeResult(dedupeAndSortIssues(issues))
	if result.Valid {
		return nil
	}
	return flowDesignPublishError(result)
}

func shouldCreateDefinitionVersion(changeCount int, source string) bool {
	return changeCount > 0 || source == model.FlowDesignVersionSourceRollback
}

// PublishDefinition 发布流程定义（校验节点配置并递增版本）。
func PublishDefinition(db *gorm.DB, actor Actor, id int64) (*PublishResult, error) {
	return publishDefinition(db, actor, id, false)
}

// PublishEntityWithOwner 按流程、实体顺序锁定并发布私有设计，引用实体不改流程版本。
func PublishEntityWithOwner(db *gorm.DB, actor Actor, id, revision int64, fingerprint string) (*model.EntityDesignDraft, error) {
	var draft *model.EntityDesignDraft
	err := db.Transaction(func(tx *gorm.DB) error {
		var owner model.FlowDefinition
		if err := tx.Where("entity_id = ? AND form_mode = ?", id, model.FlowFormModeSelf).Order("id").Limit(1).Find(&owner).Error; err != nil {
			return err
		}
		if owner.ID != 0 {
			def, err := lockDefinitionByID(tx, owner.ID)
			if err != nil {
				return err
			}
			if err := requireDefinitionManage(def, actor); err != nil {
				return entity.ErrNoPermission
			}
			if def.Status != model.FlowStatusPublished && def.Status != model.FlowStatusDraft {
				return ErrDefinitionStatusConflict
			}
			owner = *def
		}
		var err error
		draft, err = entity.PublishWithOwner(tx, id, actor.UID, revision, fingerprint, owner.ID, func(inner *gorm.DB) error {
			if _, err := publishDefinition(inner, actor, owner.ID, owner.Status == model.FlowStatusPublished); err != nil {
				return err
			}
			if owner.Status == model.FlowStatusDraft {
				return nil
			}
			return rebaseOwnerDraftTx(inner, actor, &owner)
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return draft, nil
}

func publishDefinition(db *gorm.DB, actor Actor, id int64, joint bool) (*PublishResult, error) {
	var res PublishResult
	err := db.Transaction(func(tx *gorm.DB) error {
		def, err := lockDefinitionByID(tx, id)
		if err != nil {
			return err
		}
		if err := requireDefinitionManage(def, actor); err != nil {
			return err
		}
		if joint {
			if def.Status != model.FlowStatusPublished && def.Status != model.FlowStatusOffline {
				return ErrDefinitionStatusConflict
			}
		} else if def.Status == model.FlowStatusPublished {
			return ErrDefinitionAlreadyPublished
		}
		if !joint && def.Status != model.FlowStatusDraft && def.Status != model.FlowStatusOffline {
			return ErrDefinitionStatusConflict
		}
		if !joint {
			if err := guardSharedFlowDraft(tx, id); err != nil {
				return err
			}
		}
		if err := entity.LockEntityDesign(tx, def.EntityID); err != nil {
			return err
		}
		ed, err := entity.GetEntity(tx, def.EntityID)
		if err != nil {
			return err
		}
		if ed.Entity.Status != model.EntityStatusPublished {
			return fmt.Errorf("%w：%s", entity.ErrEntityNotPublished, ed.Entity.Name)
		}

		fieldTypes := formFieldTypesFromEntity(ed.Fields)
		if len(def.FormJSON) > 0 {
			normalizedForm, err := normalizeFormJSON(def.FormJSON)
			if err != nil {
				return err
			}
			specs, _, err := buildFormFieldSpecsForEntity(
				tx, def.EntityID, normalizedForm,
			)
			if err != nil {
				return err
			}
			fieldTypes = formFieldTypesFromSpecs(specs)
		}
		validation, err := ValidateFlowDesign(tx, actor, id, DesignCheckInput{})
		if err != nil {
			return err
		}
		if !validation.Valid {
			return flowDesignPublishError(validation)
		}
		entityValidation, err := entity.ValidateEntityDesign(
			tx, def.EntityID, nil,
		)
		if err != nil {
			return err
		}
		if !entityValidation.Valid {
			return flowDesignPublishError(entityValidation)
		}

		newVersion := def.Version + 1
		updates := map[string]any{
			"status":      model.FlowStatusPublished,
			"version":     newVersion,
			"update_uid":  actor.UID,
			"update_time": time.Now(),
		}
		changes := []fieldChange{
			fieldChangeOf("status", def.Status, model.FlowStatusPublished),
			fieldChangeOf("version", def.Version, newVersion),
		}
		if def.Type != model.FlowKindNormal {
			if len(def.FlowJSON) > 0 {
				normalizedFlow, err := normalizeFlowJSON(def.FlowJSON)
				if err != nil {
					return err
				}
				if err := validateFlowJSONForPublish(normalizedFlow, fieldTypes); err != nil {
					return err
				}
				nodeDTOs, err := flowNodeDTOsFromFlowJSON(normalizedFlow)
				if err != nil {
					return err
				}
				if err := ValidateForPublish(nodeDTOs); err != nil {
					return err
				}
				oldNodes, err := loadFlowNodes(tx, id)
				if err != nil {
					return err
				}
				nodeDTOs, err = reconcileFlowNodes(oldNodes, nodeDTOs)
				if err != nil {
					return err
				}
				if err := ValidateForPublish(nodeDTOs); err != nil {
					return err
				}
				savedNodes := oldNodes
				oldNodeContent, err := canonicalFlowNodeContentText(oldNodes)
				if err != nil {
					return err
				}
				newNodeContent, err := canonicalFlowNodeContentText(nodeDTOs)
				if err != nil {
					return err
				}
				if oldNodeContent != newNodeContent {
					savedNodes, err = replaceFlowNodesTx(tx, id, nodeDTOs)
					if err != nil {
						return err
					}
				}
				oldNodesText, err := jsonText(oldNodes)
				if err != nil {
					return err
				}
				savedNodesText, err := jsonText(savedNodes)
				if err != nil {
					return err
				}
				if oldNodesText != savedNodesText {
					changes = append(changes, fieldChange{Field: "nodes", Old: oldNodesText, New: savedNodesText})
				}
				flowText, err := jsonText(normalizedFlow)
				if err != nil {
					return err
				}
				oldFlowText, err := jsonTextOrEmpty(def.FlowJSON)
				if err != nil {
					return err
				}
				if flowText != oldFlowText {
					updates["flow_json"] = flowText
					changes = append(changes, fieldChange{Field: "flow_json", Old: oldFlowText, New: flowText})
				}
			} else {
				nodes, err := loadFlowNodes(tx, id)
				if err != nil {
					return err
				}
				if err := ValidateForPublish(nodes); err != nil {
					return err
				}
			}
		}
		if err := tx.Model(&model.FlowDefinition{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		if err := auditUpdateTx(tx, model.FlowDefinition{}.TableName(), id, actor.UID, changes); err != nil {
			return err
		}
		if err := createDefinitionVersionTx(
			tx, id, actor.UID, model.FlowDesignVersionSourcePublish, 0,
		); err != nil {
			return err
		}
		res = PublishResult{Version: newVersion, Status: model.FlowStatusPublished}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func flowDesignPublishError(result design.Result) error {
	messages := make([]string, 0, 3)
	nodes := make([]FlowValidationNode, 0, len(result.Issues))
	errorType := "design.invalid"
	for _, issue := range result.Issues {
		if issue.Severity != design.SeverityError {
			continue
		}
		if len(messages) == 0 {
			errorType = issue.Rule
		}
		if len(messages) < 3 {
			messages = append(messages, issue.Message)
		}
		if issue.NodeID != "" {
			nodes = append(nodes, FlowValidationNode{NodeID: issue.NodeID})
		}
	}
	if len(messages) == 0 {
		return ErrDefinitionDesignInvalid
	}
	return &FlowValidationError{
		ErrorType: errorType,
		Nodes:     compactValidationNodes(nodes),
		Message:   ErrDefinitionDesignInvalid.Error() + "：" + strings.Join(messages, "；"),
		Cause:     ErrDefinitionDesignInvalid,
	}
}

func normalizeDefinitionCreateMeta(groupID int64, kind int, bgColor string) (int, string, error) {
	if groupID < 0 {
		return 0, "", ErrDefinitionGroupInvalid
	}
	if kind == 0 {
		kind = model.FlowKindApproval
	}
	if kind != model.FlowKindNormal && kind != model.FlowKindApproval {
		return 0, "", ErrDefinitionKindInvalid
	}
	color, err := normalizeDefinitionBgColor(bgColor)
	if err != nil {
		return 0, "", err
	}
	return kind, color, nil
}

func normalizeDefinitionBgColor(raw string) (string, error) {
	color := strings.TrimSpace(raw)
	if color == "" {
		color = "#1677ff"
	}
	if utf8.RuneCountInString(color) > 32 {
		return "", ErrDefinitionBgColorInvalid
	}
	return color, nil
}

func preferredDescription(description, desc *string) *string {
	if description != nil {
		return description
	}
	return desc
}

func effectiveFormJSONForDefinition(def *model.FlowDefinition, ed *entity.EntityDetail) (map[string]any, error) {
	if def != nil && len(def.FormJSON) > 0 {
		if normalized, err := normalizeFormJSON(def.FormJSON); err == nil {
			return normalized, nil
		}
	}
	return formJSONFromEntity(ed), nil
}

func replaceFlowNodesTx(tx *gorm.DB, flowID int64, nodes []FlowNodeDTO) ([]FlowNodeDTO, error) {
	if err := tx.Where("flow_id = ?", flowID).Delete(&model.FlowNode{}).Error; err != nil {
		return nil, err
	}
	models := make([]model.FlowNode, 0, len(nodes))
	for _, node := range nodes {
		item, err := nodeModelFromDTO(node, flowID)
		if err != nil {
			return nil, err
		}
		models = append(models, item)
	}
	if len(models) > 0 {
		if err := tx.Create(&models).Error; err != nil {
			return nil, err
		}
	}
	saved := make([]FlowNodeDTO, 0, len(models))
	for i := range models {
		dto, err := nodeDTOFromModel(&models[i])
		if err != nil {
			return nil, err
		}
		saved = append(saved, dto)
	}
	return saved, nil
}

func stripFlowNodeRuntimeFields(nodes []map[string]any) []map[string]any {
	out := make([]map[string]any, len(nodes))
	for index, node := range nodes {
		cloned, _ := cloneJSONValue(node).(map[string]any)
		if cloned == nil {
			cloned = map[string]any{}
		}
		for _, key := range []string{"id", "flow_id", "create_time", "update_time"} {
			delete(cloned, key)
		}
		out[index] = cloned
	}
	return out
}

func canonicalDesignFlowText(def *model.FlowDefinition, oldNodes []FlowNodeDTO) (string, error) {
	if def != nil && len(def.FlowJSON) > 0 {
		if normalized, err := normalizeFlowJSON(def.FlowJSON); err == nil {
			return jsonText(stripFlowNodeRuntimeFields(normalized))
		}
		return jsonText(def.FlowJSON)
	}
	if len(oldNodes) > 0 {
		normalized, err := normalizeFlowJSON(flowJSONFromNodes(oldNodes))
		if err != nil {
			return "", err
		}
		return jsonText(stripFlowNodeRuntimeFields(normalized))
	}
	return "[]", nil
}

func canonicalFlowNodeContentText(nodes []FlowNodeDTO) (string, error) {
	normalized, err := normalizeNodes(nodes)
	if err != nil {
		return "", err
	}
	sanitized := make([]FlowNodeDTO, len(normalized))
	for index, node := range normalized {
		node.ID = 0
		node.FlowID = 0
		sanitized[index] = node
	}
	return jsonText(sanitized)
}

func jsonTextOrEmpty(v any) (string, error) {
	switch x := v.(type) {
	case nil:
		return "", nil
	case map[string]any:
		if len(x) == 0 {
			return "", nil
		}
	case JSONMap:
		if len(x) == 0 {
			return "", nil
		}
	case []map[string]any:
		if len(x) == 0 {
			return "", nil
		}
	case JSONList:
		if len(x) == 0 {
			return "", nil
		}
	}
	return jsonText(v)
}

// OfflineDefinition 下架已发布流程。
func OfflineDefinition(db *gorm.DB, actor Actor, id int64) (*OfflineResult, error) {
	var res OfflineResult
	err := db.Transaction(func(tx *gorm.DB) error {
		def, err := lockDefinitionByID(tx, id)
		if err != nil {
			return err
		}
		if err := requireDefinitionManage(def, actor); err != nil {
			return err
		}
		if def.Status != model.FlowStatusPublished {
			return ErrDefinitionStatusConflict
		}
		if err := tx.Model(&model.FlowDefinition{}).Where("id = ?", id).Updates(map[string]any{
			"status":      model.FlowStatusOffline,
			"update_uid":  actor.UID,
			"update_time": time.Now(),
		}).Error; err != nil {
			return err
		}
		if err := auditUpdateTx(tx, model.FlowDefinition{}.TableName(), id, actor.UID, []fieldChange{
			fieldChangeOf("status", def.Status, model.FlowStatusOffline),
		}); err != nil {
			return err
		}
		res = OfflineResult{Status: model.FlowStatusOffline}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func nonNilFields(fields []model.EntityField) []model.EntityField {
	if fields == nil {
		return []model.EntityField{}
	}
	return fields
}

func nonNilLayouts(layouts []model.EntityLayout) []model.EntityLayout {
	if layouts == nil {
		return []model.EntityLayout{}
	}
	return layouts
}

func nonNilRelations(relations []model.EntityRelation) []model.EntityRelation {
	if relations == nil {
		return []model.EntityRelation{}
	}
	return relations
}
