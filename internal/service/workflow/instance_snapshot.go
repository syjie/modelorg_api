package workflow

import (
	"encoding/json"
	"fmt"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

type instanceDesignSnapshot struct {
	Form  map[string]any
	Fill  map[string]any
	Flow  []map[string]any
	Nodes []map[string]any
}

func snapshotNodesToMaps(nodes []FlowNodeDTO) ([]map[string]any, error) {
	if len(nodes) == 0 {
		return []map[string]any{}, nil
	}
	normalized, err := normalizeNodes(nodes)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	if err := jsoncodec.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []map[string]any{}
	}
	return out, nil
}

func snapshotMapsToNodes(rows []map[string]any) ([]FlowNodeDTO, error) {
	if len(rows) == 0 {
		return []FlowNodeDTO{}, nil
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	var out []FlowNodeDTO
	if err := jsoncodec.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("实例节点快照解析失败: %w", err)
	}
	return normalizeNodes(out)
}

func buildInstanceSnapshot(def *model.FlowDefinition, nodes []FlowNodeDTO, ed *entity.EntityDetail) (instanceDesignSnapshot, error) {
	snap := instanceDesignSnapshot{
		Form:  map[string]any{},
		Fill:  map[string]any{},
		Flow:  []map[string]any{},
		Nodes: []map[string]any{},
	}
	if def != nil && len(def.FormJSON) > 0 {
		if normalized, err := normalizeFormJSON(def.FormJSON); err == nil {
			snap.Form = normalized
		}
	}
	if len(snap.Form) == 0 {
		snap.Form = formJSONFromEntity(ed)
	}

	fillMap, err := fillConfigToMap(fillConfigForDefinition(def))
	if err != nil {
		return snap, err
	}
	snap.Fill = fillMap

	snap.Flow = effectiveFlowJSON(def, nodes)
	nodeMaps, err := snapshotNodesToMaps(nodes)
	if err != nil {
		return snap, err
	}
	snap.Nodes = nodeMaps
	return snap, nil
}

func applyInstanceSnapshot(inst *model.FlowInstance, snap instanceDesignSnapshot) {
	inst.FormSnapshotJSON = snap.Form
	inst.FillSnapshotJSON = snap.Fill
	inst.FlowSnapshotJSON = snap.Flow
	inst.NodesSnapshotJSON = snap.Nodes
}

func ensureInstanceSnapshotTx(
	tx *gorm.DB,
	inst *model.FlowInstance,
	def *model.FlowDefinition,
	nodes []FlowNodeDTO,
	ed *entity.EntityDetail,
) error {
	if inst == nil {
		return nil
	}
	if len(inst.FormSnapshotJSON) > 0 && len(inst.FillSnapshotJSON) > 0 &&
		len(inst.FlowSnapshotJSON) > 0 && len(inst.NodesSnapshotJSON) > 0 {
		return nil
	}
	snap, err := buildInstanceSnapshot(def, nodes, ed)
	if err != nil {
		return err
	}
	updates := map[string]any{}
	if len(inst.FormSnapshotJSON) == 0 {
		inst.FormSnapshotJSON = snap.Form
		text, err := jsonText(snap.Form)
		if err != nil {
			return err
		}
		updates["form_snapshot_json"] = text
	}
	if len(inst.FillSnapshotJSON) == 0 {
		inst.FillSnapshotJSON = snap.Fill
		text, err := jsonText(snap.Fill)
		if err != nil {
			return err
		}
		updates["fill_snapshot_json"] = text
	}
	if len(inst.FlowSnapshotJSON) == 0 {
		inst.FlowSnapshotJSON = snap.Flow
		text, err := jsonText(snap.Flow)
		if err != nil {
			return err
		}
		updates["flow_snapshot_json"] = text
	}
	if len(inst.NodesSnapshotJSON) == 0 {
		inst.NodesSnapshotJSON = snap.Nodes
		text, err := jsonText(snap.Nodes)
		if err != nil {
			return err
		}
		updates["nodes_snapshot_json"] = text
	}
	if len(updates) == 0 {
		return nil
	}
	return tx.Model(&model.FlowInstance{}).Where("id = ?", inst.ID).Updates(updates).Error
}

func loadInstanceNodesSnapshotTx(tx *gorm.DB, inst *model.FlowInstance) ([]FlowNodeDTO, error) {
	if inst == nil {
		return nil, ErrInstanceNotFound
	}
	if len(inst.NodesSnapshotJSON) > 0 {
		nodes, err := snapshotMapsToNodes(inst.NodesSnapshotJSON)
		if err == nil {
			return nodes, nil
		}
	}
	if len(inst.FlowSnapshotJSON) > 0 {
		if nodes, err := normalizeFlowJSON(inst.FlowSnapshotJSON); err == nil {
			if dtos, err := flowNodeDTOsFromFlowJSON(nodes); err == nil {
				return dtos, nil
			}
		}
	}
	return loadFlowNodes(tx, inst.FlowID)
}

// instanceDesignForDetail 返回实例运行态使用的设计快照；历史实例回落实时设计。
func instanceDesignForDetail(
	inst *model.FlowInstance,
	def *model.FlowDefinition,
	ed *entity.EntityDetail,
	liveNodes []FlowNodeDTO,
) (map[string]any, map[string]any, []map[string]any, []FlowNodeDTO) {
	nodes := liveNodes
	if inst != nil && len(inst.NodesSnapshotJSON) > 0 {
		if snapshotNodes, err := snapshotMapsToNodes(inst.NodesSnapshotJSON); err == nil {
			nodes = snapshotNodes
		}
	} else if inst != nil && len(inst.FlowSnapshotJSON) > 0 {
		if normalized, err := normalizeFlowJSON(inst.FlowSnapshotJSON); err == nil {
			if snapshotNodes, err := flowNodeDTOsFromFlowJSON(normalized); err == nil {
				nodes = snapshotNodes
			}
		}
	}

	form := map[string]any{}
	if inst != nil && len(inst.FormSnapshotJSON) > 0 {
		if normalized, err := normalizeFormJSON(inst.FormSnapshotJSON); err == nil {
			form = normalized
		}
	}
	if len(form) == 0 {
		if def != nil && len(def.FormJSON) > 0 {
			if normalized, err := normalizeFormJSON(def.FormJSON); err == nil {
				form = normalized
			}
		}
	}
	if len(form) == 0 {
		form = formJSONFromEntity(ed)
	}

	fillMap := map[string]any{}
	if inst != nil && len(inst.FillSnapshotJSON) > 0 {
		if normalized, err := fillConfigToMap(NormalizeFillConfig(inst.FillSnapshotJSON)); err == nil {
			fillMap = normalized
		}
	}
	if len(fillMap) == 0 {
		if normalized, err := fillConfigToMap(fillConfigForDefinition(def)); err == nil {
			fillMap = normalized
		}
	}

	flow := []map[string]any{}
	if inst != nil && len(inst.FlowSnapshotJSON) > 0 {
		if normalized, err := normalizeFlowJSON(inst.FlowSnapshotJSON); err == nil {
			flow = normalized
		}
	}
	if len(flow) == 0 {
		flow = effectiveFlowJSON(def, nodes)
	}
	return form, fillMap, flow, nodes
}
