package entity

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"modelorg-api/internal/design"
	"modelorg-api/internal/formula"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"
	"modelorg-api/internal/rules"

	"gorm.io/gorm"
)

// DependencyNode 是字段依赖图中的节点。
type DependencyNode struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Field string `json:"field,omitempty"`
	Label string `json:"label"`
}

// DependencyEdge 是字段依赖图中的有向边。
type DependencyEdge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Kind  string `json:"kind"`
	Label string `json:"label,omitempty"`
}

// DependencyWriterConflict 表示同一字段存在多个赋值者。
type DependencyWriterConflict struct {
	Field   string   `json:"field"`
	Label   string   `json:"label"`
	Writers []string `json:"writers"`
}

// EntityDependencyGraph 是实体字段上游、下游、环路与赋值冲突的汇总。
type EntityDependencyGraph struct {
	EntityID  int64                      `json:"entity_id"`
	Nodes     []DependencyNode           `json:"nodes"`
	Edges     []DependencyEdge           `json:"edges"`
	Cycles    [][]string                 `json:"cycles"`
	Conflicts []DependencyWriterConflict `json:"conflicts"`
}

type dependencyAnalysis struct {
	writers map[string][]string
	edges   map[string][]string
}

// ValidateEntityDependencySet 合并实体与同实体流程的字段依赖并检查跨层冲突。
func ValidateEntityDependencySet(
	detail *EntityDetail,
	ruleList []rules.Rule,
	definitions []model.FlowDefinition,
) []design.Issue {
	issues := ValidateEntityFormulaSet(detail, ruleList)
	issues = append(
		issues,
		validateEntityCrossFlowDependencies(detail, ruleList, definitions)...,
	)
	return issues
}

func validateEntityCrossFlowDependencies(
	detail *EntityDetail,
	ruleList []rules.Rule,
	definitions []model.FlowDefinition,
) []design.Issue {
	if detail == nil || len(definitions) == 0 {
		return nil
	}
	baseIssues := ValidateEntityFormulaSet(detail, ruleList)
	issues := make([]design.Issue, 0)
	base := analyzeEntityDependencies(detail, ruleList, nil)
	full := analyzeEntityDependencies(detail, ruleList, definitions)
	blockedFields := make(map[string]bool)
	for _, issue := range baseIssues {
		if issue.Severity != design.SeverityError {
			continue
		}
		if issue.Rule == "rule.multiple_writers" ||
			issue.Rule == "rule.computed_field_write" ||
			issue.Rule == "relation.writeback_computed_field" {
			blockedFields[issue.Field] = true
		}
	}
	targets := make([]string, 0, len(full.writers))
	for target := range full.writers {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	for _, target := range targets {
		if blockedFields[target] {
			continue
		}
		ids := uniqueFieldNames(full.writers[target])
		if len(ids) <= 1 || !hasFlowDependencyWriter(ids) {
			continue
		}
		sort.Strings(ids)
		issues = append(issues, design.Issue{
			Rule: "rule.multiple_writers", Severity: design.SeverityError,
			Step: "rules", EntityID: detail.Entity.ID, Field: target,
			Path: "dependencies." + target,
			Message: fmt.Sprintf(
				"字段 %s 存在多个赋值者：%s", target, strings.Join(ids, "、"),
			),
		})
	}
	baseCycles := make(map[string]bool)
	for _, cycle := range findFieldDependencyCycles(base.edges) {
		baseCycles[dependencyCycleKey(cycle)] = true
	}
	for _, cycle := range findFieldDependencyCycles(full.edges) {
		if baseCycles[dependencyCycleKey(cycle)] {
			continue
		}
		issues = append(issues, design.Issue{
			Rule: "formula.dependency_cycle", Severity: design.SeverityError,
			Step: "fields", EntityID: detail.Entity.ID, Field: cycle[0],
			Path:    "fields." + cycle[0] + ".formula_json",
			Message: "实体与流程赋值存在完整环路：" + strings.Join(cycle, " → "),
		})
	}
	return issues
}

func analyzeEntityDependencies(
	detail *EntityDetail,
	ruleList []rules.Rule,
	definitions []model.FlowDefinition,
) dependencyAnalysis {
	analysis := dependencyAnalysis{
		writers: make(map[string][]string),
		edges:   make(map[string][]string),
	}
	fieldCodes := make(map[string]bool)
	fieldByID := make(map[int64]string)
	for _, field := range detail.Fields {
		if field.Status != model.FieldStatusEnabled {
			continue
		}
		fieldCodes[field.Field] = true
		fieldByID[field.ID] = field.Field
	}
	addWriter := func(target, writer string) {
		if target == "" || writer == "" || !fieldCodes[target] {
			return
		}
		for _, existing := range analysis.writers[target] {
			if existing == writer {
				return
			}
		}
		analysis.writers[target] = append(analysis.writers[target], writer)
	}
	addEdge := func(from, to string) {
		if from == "" || to == "" || from == to ||
			!fieldCodes[from] || !fieldCodes[to] {
			return
		}
		for _, existing := range analysis.edges[from] {
			if existing == to {
				return
			}
		}
		analysis.edges[from] = append(analysis.edges[from], to)
	}
	addReadWrites := func(reads, writes []string) {
		for _, read := range uniqueFieldNames(reads) {
			for _, write := range uniqueFieldNames(writes) {
				addEdge(read, write)
			}
		}
	}

	for _, relation := range detail.Relations {
		lookupField := fieldByID[relation.FieldID]
		writer := fmt.Sprintf("relation:%d", relation.ID)
		if relation.ID == 0 && lookupField != "" {
			writer = "relation_field:" + lookupField
		}
		for target, rawSource := range relation.WritebackJSON {
			if _, _, ok := lookupWritebackMapping(rawSource); !ok {
				continue
			}
			addWriter(target, writer)
			addEdge(lookupField, target)
		}
	}
	for _, field := range detail.Fields {
		if field.Status != model.FieldStatusEnabled {
			continue
		}
		config, ok, err := FieldFormula(field)
		if err != nil || !ok {
			continue
		}
		addWriter(field.Field, "entity_formula:"+field.Field)
		for _, dependency := range config.Dependencies() {
			addEdge(dependency, field.Field)
		}
	}
	for index, rule := range ruleList {
		if !rule.Enabled {
			continue
		}
		ruleID := strings.TrimSpace(rule.ID)
		if ruleID == "" {
			ruleID = fmt.Sprintf("%d", index+1)
		}
		reads := ruleConditionFields(rule.When)
		writes := make([]string, 0)
		for _, action := range append(append([]rules.Action{}, rule.Then...), rule.Else...) {
			if action.LookupField != "" {
				reads = append(reads, action.LookupField)
			}
			if action.Target == "" || action.Action != rules.ActionSet &&
				action.Action != rules.ActionClear &&
				action.Action != rules.ActionFillLookup {
				continue
			}
			writes = append(writes, action.Target)
			addWriter(action.Target, "entity_rule:"+ruleID)
		}
		addReadWrites(reads, writes)
	}
	for _, definition := range definitions {
		for _, config := range dependencyFormFormulas(definition.FormJSON) {
			target := strings.TrimSpace(config.Target)
			addWriter(
				target,
				fmt.Sprintf("form_formula:%d:%s", definition.ID, target),
			)
			for _, dependency := range config.Dependencies() {
				addEdge(dependency, target)
			}
		}
		for index, rule := range dependencyFormRules(definition.FormJSON) {
			if !rule.Enabled {
				continue
			}
			ruleID := strings.TrimSpace(rule.ID)
			if ruleID == "" {
				ruleID = fmt.Sprintf("%d", index+1)
			}
			reads := ruleConditionFields(rule.When)
			writes := make([]string, 0)
			for _, action := range append(append([]rules.Action{}, rule.Then...), rule.Else...) {
				if action.LookupField != "" {
					reads = append(reads, action.LookupField)
				}
				if action.Target == "" || action.Action != rules.ActionSet &&
					action.Action != rules.ActionClear &&
					action.Action != rules.ActionFillLookup {
					continue
				}
				writes = append(writes, action.Target)
				addWriter(
					action.Target,
					fmt.Sprintf("form_rule:%d:%s", definition.ID, ruleID),
				)
			}
			addReadWrites(reads, writes)
		}
		for _, update := range dependencyFlowUpdates(definition) {
			writer := dependencyFlowUpdateWriter(definition.ID, update)
			reads := dependencyFlowUpdateSources(update)
			writes := dependencyFlowUpdateTargets(update)
			for _, target := range writes {
				addWriter(target, writer)
			}
			addReadWrites(reads, writes)
		}
	}
	return analysis
}

func hasFlowDependencyWriter(ids []string) bool {
	for _, id := range ids {
		if strings.HasPrefix(id, "form_formula:") ||
			strings.HasPrefix(id, "form_rule:") ||
			strings.HasPrefix(id, "flow_update:") {
			return true
		}
	}
	return false
}

func dependencyCycleKey(cycle []string) string {
	if len(cycle) > 1 && cycle[0] == cycle[len(cycle)-1] {
		cycle = cycle[:len(cycle)-1]
	}
	nodes := uniqueFieldNames(cycle)
	sort.Strings(nodes)
	return strings.Join(nodes, "\x00")
}

// GetEntityDependencyGraph 汇总关联、实体公式、规则与流程表单公式/分支引用。
func GetEntityDependencyGraph(db *gorm.DB, entityID int64) (*EntityDependencyGraph, error) {
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	graph := &EntityDependencyGraph{
		EntityID: entityID, Nodes: []DependencyNode{}, Edges: []DependencyEdge{},
		Cycles: [][]string{}, Conflicts: []DependencyWriterConflict{},
	}
	fieldByCode := make(map[string]string, len(detail.Fields))
	for _, field := range detail.Fields {
		if field.Status != 1 {
			continue
		}
		fieldByCode[field.Field] = field.Label
		graph.Nodes = append(graph.Nodes, DependencyNode{
			ID: "field:" + field.Field, Kind: "field", Field: field.Field, Label: field.Label,
		})
	}
	seenNode := make(map[string]struct{}, len(graph.Nodes))
	for _, node := range graph.Nodes {
		seenNode[node.ID] = struct{}{}
	}
	addNode := func(node DependencyNode) {
		if _, exists := seenNode[node.ID]; exists {
			return
		}
		seenNode[node.ID] = struct{}{}
		graph.Nodes = append(graph.Nodes, node)
	}
	seenEdge := make(map[string]struct{})
	addEdge := func(edge DependencyEdge) {
		key := edge.From + "\x00" + edge.To + "\x00" + edge.Kind
		if _, exists := seenEdge[key]; exists {
			return
		}
		seenEdge[key] = struct{}{}
		graph.Edges = append(graph.Edges, edge)
	}
	fieldEdges := make(map[string][]string)
	addFieldEdge := func(from, to string) {
		if from == "" || to == "" || from == to {
			return
		}
		fieldEdges[from] = append(fieldEdges[from], to)
	}
	computed := make(map[string]bool)
	for _, field := range detail.Fields {
		if field.Status != 1 || !IsComputedField(field) {
			continue
		}
		config, ok, err := FieldFormula(field)
		if err != nil || !ok {
			continue
		}
		computed[field.Field] = true
		nodeID := "formula:" + field.Field
		addNode(DependencyNode{
			ID: nodeID, Kind: "formula", Field: field.Field,
			Label: fmt.Sprintf("%s 的计算公式", field.Label),
		})
		addEdge(DependencyEdge{
			From: nodeID, To: "field:" + field.Field, Kind: "formula_output",
		})
		for _, dependency := range config.Dependencies() {
			if _, exists := fieldByCode[dependency]; !exists {
				continue
			}
			addEdge(DependencyEdge{
				From: "field:" + dependency, To: nodeID,
				Kind: "formula_input", Label: "公式引用",
			})
			addFieldEdge(dependency, field.Field)
		}
	}
	ruleList, err := loadEntityRules(db, entityID)
	if err != nil {
		return nil, err
	}
	writers := make(map[string][]string)
	for _, rule := range ruleList {
		if !rule.Enabled {
			continue
		}
		nodeID := "rule:" + rule.ID
		addNode(DependencyNode{ID: nodeID, Kind: "rule", Label: rule.Name})
		for _, field := range uniqueFieldNames(ruleConditionFields(rule.When)) {
			if _, exists := fieldByCode[field]; !exists {
				continue
			}
			addEdge(DependencyEdge{
				From: "field:" + field, To: nodeID, Kind: "rule_condition", Label: "条件判断",
			})
		}
		ruleReads := ruleConditionFields(rule.When)
		for _, action := range append(append([]rules.Action{}, rule.Then...), rule.Else...) {
			if action.LookupField != "" {
				ruleReads = append(ruleReads, action.LookupField)
				if _, exists := fieldByCode[action.LookupField]; exists {
					addEdge(DependencyEdge{
						From: "field:" + action.LookupField, To: nodeID,
						Kind: "rule_lookup", Label: "关联取值",
					})
				}
			}
			if action.Target == "" {
				continue
			}
			if _, exists := fieldByCode[action.Target]; !exists {
				continue
			}
			addEdge(DependencyEdge{
				From: nodeID, To: "field:" + action.Target,
				Kind: "rule_action", Label: action.Action,
			})
			if action.Action == rules.ActionSet || action.Action == rules.ActionClear ||
				action.Action == rules.ActionFillLookup {
				writers[action.Target] = append(writers[action.Target], "rule:"+rule.ID)
			}
		}
		for _, read := range uniqueFieldNames(ruleReads) {
			for _, action := range append(append([]rules.Action{}, rule.Then...), rule.Else...) {
				if action.Action == rules.ActionSet || action.Action == rules.ActionClear ||
					action.Action == rules.ActionFillLookup {
					addFieldEdge(read, action.Target)
				}
			}
		}
	}
	for field := range computed {
		writers[field] = append(writers[field], "formula:"+field)
	}
	for _, relation := range detail.Relations {
		nodeID := fmt.Sprintf("relation:%d", relation.ID)
		addNode(DependencyNode{
			ID: nodeID, Kind: "relation", Label: relation.RelationName,
		})
		lookupField := ""
		for _, field := range detail.Fields {
			if field.ID == relation.FieldID && field.Status == 1 {
				lookupField = field.Field
				addEdge(DependencyEdge{
					From: "field:" + field.Field, To: nodeID,
					Kind: "relation_lookup", Label: "查找关联",
				})
			}
		}
		for target, rawSource := range relation.WritebackJSON {
			source, _, ok := lookupWritebackMapping(rawSource)
			if !ok {
				continue
			}
			sourceNodeID := fmt.Sprintf("relation_source:%d:%s", relation.ID, source)
			addNode(DependencyNode{
				ID: sourceNodeID, Kind: "field", Field: source,
				Label: fmt.Sprintf("%s（关联来源字段）", source),
			})
			addEdge(DependencyEdge{
				From: sourceNodeID, To: nodeID,
				Kind: "relation_source", Label: "带出来源",
			})
			if _, exists := fieldByCode[target]; exists {
				addEdge(DependencyEdge{
					From: nodeID, To: "field:" + target,
					Kind: "relation_writeback", Label: "带出目标",
				})
				writers[target] = append(
					writers[target], fmt.Sprintf("relation:%d", relation.ID),
				)
				if lookupField != "" {
					addFieldEdge(lookupField, target)
				}
			}
		}
	}
	var definitions []model.FlowDefinition
	if err := db.Where("entity_id = ?", entityID).Order("id asc").Find(&definitions).Error; err != nil {
		return nil, err
	}
	writers = dependencyFlowWriters(writers, definitions)
	for _, definition := range definitions {
		for _, config := range dependencyFormFormulas(definition.FormJSON) {
			target := strings.TrimSpace(config.Target)
			if target == "" {
				continue
			}
			if _, exists := fieldByCode[target]; !exists {
				continue
			}
			nodeID := fmt.Sprintf("form_formula:%d:%s", definition.ID, target)
			addNode(DependencyNode{
				ID: nodeID, Kind: "formula", Field: target,
				Label: fmt.Sprintf("%s 的表单公式", definition.Name),
			})
			addEdge(DependencyEdge{
				From: nodeID, To: "field:" + target,
				Kind: "form_formula", Label: "表单公式写入",
			})
			for _, dependency := range config.Dependencies() {
				if _, exists := fieldByCode[dependency]; !exists {
					continue
				}
				addEdge(DependencyEdge{
					From: "field:" + dependency, To: nodeID,
					Kind: "form_formula", Label: "表单公式引用",
				})
				addFieldEdge(dependency, target)
			}
		}
		for index, rule := range dependencyFormRules(definition.FormJSON) {
			if !rule.Enabled {
				continue
			}
			ruleID := strings.TrimSpace(rule.ID)
			if ruleID == "" {
				ruleID = fmt.Sprintf("%d", index+1)
			}
			nodeID := fmt.Sprintf("form_rule:%d:%s", definition.ID, ruleID)
			addNode(DependencyNode{
				ID: nodeID, Kind: "rule",
				Label: fmt.Sprintf("%s · %s", definition.Name, rule.Name),
			})
			reads := uniqueFieldNames(ruleConditionFields(rule.When))
			for _, field := range reads {
				if _, exists := fieldByCode[field]; !exists {
					continue
				}
				addEdge(DependencyEdge{
					From: "field:" + field, To: nodeID,
					Kind: "form_rule", Label: "表单规则条件",
				})
			}
			actions := append(append([]rules.Action{}, rule.Then...), rule.Else...)
			for _, action := range actions {
				if action.LookupField != "" {
					reads = append(reads, action.LookupField)
					if _, exists := fieldByCode[action.LookupField]; exists {
						addEdge(DependencyEdge{
							From: "field:" + action.LookupField, To: nodeID,
							Kind: "form_rule", Label: "关联取值",
						})
					}
				}
			}
			reads = uniqueFieldNames(reads)
			for _, action := range actions {
				if action.Target == "" || action.Action != rules.ActionSet &&
					action.Action != rules.ActionClear &&
					action.Action != rules.ActionFillLookup {
					continue
				}
				if _, exists := fieldByCode[action.Target]; !exists {
					continue
				}
				addEdge(DependencyEdge{
					From: nodeID, To: "field:" + action.Target,
					Kind: "form_rule", Label: action.Action,
				})
				for _, read := range reads {
					addFieldEdge(read, action.Target)
				}
			}
		}
		for _, update := range dependencyFlowUpdates(definition) {
			nodeID := dependencyFlowUpdateWriter(definition.ID, update)
			addNode(DependencyNode{
				ID: nodeID, Kind: "flow_update",
				Label: fmt.Sprintf("%s · 更新节点 %s", definition.Name, update.NodeID),
			})
			targets := dependencyFlowUpdateTargets(update)
			for _, source := range dependencyFlowUpdateSources(update) {
				if _, exists := fieldByCode[source]; !exists {
					continue
				}
				addEdge(DependencyEdge{
					From: "field:" + source, To: nodeID,
					Kind: "flow_update", Label: "更新节点输入",
				})
			}
			for _, target := range targets {
				if _, exists := fieldByCode[target]; !exists {
					continue
				}
				addEdge(DependencyEdge{
					From: nodeID, To: "field:" + target,
					Kind: "flow_update", Label: "流程更新写入",
				})
				for _, source := range dependencyFlowUpdateSources(update) {
					addFieldEdge(source, target)
				}
			}
		}
		nodeID := fmt.Sprintf("flow:%d", definition.ID)
		added := false
		for _, found := range scanFlowMetadataReferences(definition.FormJSON, definition.FillJSON, definition.FlowJSON) {
			if _, exists := fieldByCode[found.field]; !exists {
				continue
			}
			if !added {
				addNode(DependencyNode{
					ID: nodeID, Kind: "flow",
					Label: fmt.Sprintf("%s（v%d）", definition.Name, definition.Version),
				})
				added = true
			}
			edgeKind := "flow_reference"
			edgeLabel := "流程引用"
			switch {
			case strings.Contains(found.path, "designer.formulas"):
				edgeKind, edgeLabel = "form_formula", "表单公式"
			case strings.Contains(found.path, "designer.rules"):
				edgeKind, edgeLabel = "form_rule", "表单联动"
			case strings.Contains(found.path, "flow_json"):
				edgeKind, edgeLabel = "flow_branch", "流程分支"
			}
			addEdge(DependencyEdge{
				From: "field:" + found.field, To: nodeID, Kind: edgeKind, Label: edgeLabel,
			})
		}
	}
	appendDependencyConflicts(graph, writers, fieldByCode)
	sort.Slice(graph.Conflicts, func(i, j int) bool {
		return graph.Conflicts[i].Field < graph.Conflicts[j].Field
	})
	graph.Cycles = findFieldDependencyCycles(fieldEdges)
	return graph, nil
}

func dependencyFlowWriters(
	base map[string][]string,
	definitions []model.FlowDefinition,
) map[string][]string {
	writers := make(map[string][]string, len(base))
	for field, ids := range base {
		writers[field] = append([]string{}, ids...)
	}
	for _, definition := range definitions {
		for _, config := range dependencyFormFormulas(definition.FormJSON) {
			target := strings.TrimSpace(config.Target)
			if target == "" {
				continue
			}
			writers[target] = append(
				writers[target],
				fmt.Sprintf("form_formula:%d:%s", definition.ID, target),
			)
		}
		for index, rule := range dependencyFormRules(definition.FormJSON) {
			if !rule.Enabled {
				continue
			}
			ruleID := strings.TrimSpace(rule.ID)
			if ruleID == "" {
				ruleID = fmt.Sprintf("%d", index+1)
			}
			nodeID := fmt.Sprintf("form_rule:%d:%s", definition.ID, ruleID)
			for _, action := range append(append([]rules.Action{}, rule.Then...), rule.Else...) {
				if action.Target == "" || action.Action != rules.ActionSet &&
					action.Action != rules.ActionClear &&
					action.Action != rules.ActionFillLookup {
					continue
				}
				writers[action.Target] = append(writers[action.Target], nodeID)
			}
		}
		for _, update := range dependencyFlowUpdates(definition) {
			writer := dependencyFlowUpdateWriter(definition.ID, update)
			for _, target := range dependencyFlowUpdateTargets(update) {
				writers[target] = append(writers[target], writer)
			}
		}
	}
	return writers
}

func entityFlowWriters(db *gorm.DB, entityID int64) (map[string][]string, error) {
	definitions, err := loadEntityFlowDefinitions(db, entityID)
	if err != nil {
		return nil, err
	}
	return dependencyFlowWriters(nil, definitions), nil
}

func loadEntityFlowDefinitions(
	db *gorm.DB,
	entityID int64,
) ([]model.FlowDefinition, error) {
	var definitions []model.FlowDefinition
	if err := db.Where("entity_id = ?", entityID).Order("id asc").Find(&definitions).Error; err != nil {
		return nil, err
	}
	return definitions, nil
}

func dependencyFormRules(form map[string]any) []rules.Rule {
	designer, _ := form["designer"].(map[string]any)
	if len(designer) == 0 {
		return nil
	}
	raw, exists := designer["rules"]
	if !exists || raw == nil {
		return nil
	}
	decoded, err := rules.Decode(raw)
	if err != nil {
		return nil
	}
	return decoded
}

func dependencyFormFormulas(form map[string]any) []formula.Config {
	designer, _ := form["designer"].(map[string]any)
	if len(designer) == 0 {
		return nil
	}
	raw, exists := designer["formulas"]
	if !exists || raw == nil {
		return nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var decoded []formula.Config
	if err := jsoncodec.Unmarshal(data, &decoded); err != nil {
		return nil
	}
	return decoded
}

type dependencyFlowUpdate struct {
	NodeID string
	Config AutomationActionConfig
}

func dependencyFlowUpdates(definition model.FlowDefinition) []dependencyFlowUpdate {
	updates := make([]dependencyFlowUpdate, 0)
	for index, node := range definition.FlowJSON {
		property, ok := node["nodeProperty"].(map[string]any)
		if !ok {
			property = node
		}
		raw, exists := property["updateConfig"]
		if !exists {
			raw = property
		}
		configMap, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		config, err := DecodeAutomationActionConfig(configMap)
		if err != nil || config.TargetEntityID != definition.EntityID ||
			len(config.Mapping) == 0 {
			continue
		}
		nodeID := strings.TrimSpace(fmt.Sprint(node["nodeId"]))
		if nodeID == "" || nodeID == "<nil>" {
			nodeID = strings.TrimSpace(fmt.Sprint(node["nodeKey"]))
		}
		if nodeID == "" || nodeID == "<nil>" {
			nodeID = fmt.Sprintf("node_%d", index+1)
		}
		updates = append(updates, dependencyFlowUpdate{
			NodeID: nodeID,
			Config: config,
		})
	}
	return updates
}

func dependencyFlowUpdateWriter(definitionID int64, update dependencyFlowUpdate) string {
	return fmt.Sprintf("flow_update:%d:%s", definitionID, update.NodeID)
}

func dependencyFlowUpdateSources(update dependencyFlowUpdate) []string {
	sources := make([]string, 0, len(update.Config.Mapping))
	for _, mapping := range update.Config.Mapping {
		if mapping.Source.Kind != "field" {
			continue
		}
		source := strings.TrimSpace(mapping.Source.Field)
		if source != "" {
			sources = append(sources, source)
		}
	}
	return uniqueFieldNames(sources)
}

func dependencyFlowUpdateTargets(update dependencyFlowUpdate) []string {
	targets := make([]string, 0, len(update.Config.Mapping))
	for _, mapping := range update.Config.Mapping {
		target := strings.TrimSpace(mapping.Target)
		if target != "" {
			targets = append(targets, target)
		}
	}
	return uniqueFieldNames(targets)
}

func appendDependencyConflicts(
	graph *EntityDependencyGraph,
	writers map[string][]string,
	fieldByCode map[string]string,
) {
	for field, ids := range writers {
		appendDependencyConflict(graph, field, ids, fieldByCode)
	}
}

func appendDependencyConflict(
	graph *EntityDependencyGraph,
	field string,
	ids []string,
	fieldByCode map[string]string,
) {
	unique := uniqueFieldNames(ids)
	if len(unique) <= 1 {
		return
	}
	for _, existing := range graph.Conflicts {
		if existing.Field == field && strings.Join(existing.Writers, "\x00") == strings.Join(unique, "\x00") {
			return
		}
	}
	graph.Conflicts = append(graph.Conflicts, DependencyWriterConflict{
		Field: field, Label: fieldByCode[field], Writers: unique,
	})
}
