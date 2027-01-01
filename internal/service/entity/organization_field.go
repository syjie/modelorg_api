package entity

import (
	"fmt"
	"strconv"
	"strings"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/system"

	"gorm.io/gorm"
)

// OrganizationFieldOption is an authorized stable ID and display label.
type OrganizationFieldOption struct {
	Value string                 `json:"value"`
	Label string                 `json:"label"`
	Group string                 `json:"group,omitempty"`
	Path  []OrganizationPathNode `json:"path,omitempty"`
}

// OrganizationPathNode identifies a department in the selection hierarchy.
type OrganizationPathNode struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func organizationPath(byID map[int64]model.Dept, id int64) []OrganizationPathNode {
	var parts []OrganizationPathNode
	seen := map[int64]bool{}
	for id > 0 && !seen[id] {
		dept, exists := byID[id]
		if !exists {
			break
		}
		seen[id] = true
		parts = append([]OrganizationPathNode{{ID: dept.ID, Name: dept.Name}}, parts...)
		id = dept.ParentID
	}
	return parts
}

func organizationPathLabel(path []OrganizationPathNode) string {
	parts := make([]string, len(path))
	for index, node := range path {
		parts[index] = node.Name
	}
	return strings.Join(parts, " / ")
}

func managedOrganization(field model.EntityField) bool {
	return (field.Type == "member" || field.Type == "department") && field.PropsJSON["designer_component"] == field.Type
}

func organizationFieldOptions(db *gorm.DB, field model.EntityField, deptID int64) ([]OrganizationFieldOption, error) {
	if !managedOrganization(field) {
		return nil, ErrUnknownField
	}
	var departments []model.Dept
	if err := db.Where("status = ?", 1).Order("sort asc, id asc").Find(&departments).Error; err != nil {
		return nil, err
	}
	byID := make(map[int64]model.Dept, len(departments))
	for _, dept := range departments {
		byID[dept.ID] = dept
	}

	scope, _ := field.PropsJSON["org_scope"].(string)
	allowed := map[int64]bool{}
	descendants := scope == "department_tree" || propsBool(field.PropsJSON, "org_include_children")
	switch scope {
	case "", "all", "specified_members":
		for _, dept := range departments {
			allowed[dept.ID] = true
		}
	case "own_department", "department_tree":
		allowed[deptID] = true
	case "specified_departments":
		ids, err := toInt64Slice(field.PropsJSON["org_department_ids"])
		if err != nil {
			return nil, fmt.Errorf("%w：指定部门范围无效", ErrValidateFailed)
		}
		for _, id := range ids {
			allowed[id] = true
		}
	default:
		return nil, fmt.Errorf("%w：组织选择范围无效", ErrValidateFailed)
	}
	if descendants {
		for _, dept := range departments {
			seen := map[int64]bool{}
			for parent := dept.ParentID; parent > 0 && !seen[parent]; parent = byID[parent].ParentID {
				if allowed[parent] {
					allowed[dept.ID] = true
					break
				}
				seen[parent] = true
			}
		}
	}
	result := []OrganizationFieldOption{}
	if field.Type == "department" {
		for _, dept := range departments {
			if allowed[dept.ID] {
				result = append(result, OrganizationFieldOption{Value: strconv.FormatInt(dept.ID, 10), Label: organizationPathLabel(organizationPath(byID, dept.ID)), Path: organizationPath(byID, dept.ID)})
			}
		}
		return result, nil
	}
	var users []model.User
	query := db.Where("status = ?", model.UserStatusEnabled)
	if scope == "specified_members" {
		ids, err := toInt64Slice(field.PropsJSON["org_member_ids"])
		if err != nil {
			return nil, fmt.Errorf("%w：指定人员范围无效", ErrValidateFailed)
		}
		query = query.Where("id IN ?", ids)
	}
	if err := query.Order("nickname asc, id asc").Find(&users).Error; err != nil {
		return nil, err
	}
	for _, user := range users {
		if user.DeptID != 0 && !allowed[user.DeptID] || user.DeptID == 0 && scope != "" && scope != "all" && scope != "specified_members" {
			continue
		}
		result = append(result, OrganizationFieldOption{Value: strconv.FormatInt(user.ID, 10), Label: user.Nickname + "（" + user.Username + "）", Group: organizationPathLabel(organizationPath(byID, user.DeptID)), Path: organizationPath(byID, user.DeptID)})
	}
	return result, nil
}

func organizationValueIDs(field model.EntityField, value any) ([]int64, error) {
	if isEmpty(value) {
		return nil, nil
	}
	if propsBool(field.PropsJSON, "multiple") {
		return toInt64Slice(value)
	}
	id, err := toInt64Safe(value)
	if err != nil {
		return nil, err
	}
	return []int64{id}, nil
}

func validateOrganizationValues(db *gorm.DB, fields []model.EntityField, values, previous map[string]any, deptID int64) error {
	for _, field := range fields {
		if !managedOrganization(field) || field.Status != model.FieldStatusEnabled {
			continue
		}
		value, present := values[field.Field]
		if !present || isEmpty(value) || previous != nil && sameJSONValue(previous[field.Field], value) {
			continue
		}
		ids, err := organizationValueIDs(field, value)
		if err != nil {
			return fieldValidationError(field.Label, "人员或部门标识无效")
		}
		old, _ := organizationValueIDs(field, previous[field.Field])
		allowed, err := organizationFieldOptions(db, field, deptID)
		if err != nil {
			return err
		}
		available := map[int64]bool{}
		for _, id := range old {
			available[id] = true
		}
		for _, option := range allowed {
			id, _ := strconv.ParseInt(option.Value, 10, 64)
			available[id] = true
		}
		seen := map[int64]bool{}
		for _, id := range ids {
			if id <= 0 || !available[id] || seen[id] {
				return fieldValidationError(field.Label, "人员或部门已停用、重复或不在授权范围")
			}
			seen[id] = true
		}
	}
	return nil
}

// RuntimeOrganizationOptions checks source entity access and field visibility.
func RuntimeOrganizationOptions(db *gorm.DB, actor system.Actor, entityID, fieldID, deptID int64) ([]OrganizationFieldOption, error) {
	if err := CheckRuntimeSchemaAccess(db, actor, entityID); err != nil {
		return nil, err
	}
	detail, err := GetEntity(db, entityID)
	if err != nil {
		return nil, err
	}
	if err := CanAccessEntity(db, detail.Entity, actor.UID, actor.IsSuper, "can_view"); err != nil {
		return nil, err
	}
	policy, err := LoadRuntimeFieldPolicy(db, detail.Entity, detail.Fields, actor.UID, actor.IsSuper)
	if err != nil {
		return nil, err
	}
	for _, field := range detail.Fields {
		if field.ID == fieldID && field.Status == model.FieldStatusEnabled && policy.CanRead(field.Field) {
			return organizationFieldOptions(db, field, deptID)
		}
	}
	return nil, ErrNoPermission
}

// DraftOrganizationOptions checks the saved design and simulates the requested identity.
func DraftOrganizationOptions(db *gorm.DB, manager RelationPreviewPrincipal, entityID, fieldID, revision, identityUID int64, childID ...int64) ([]OrganizationFieldOption, error) {
	var result []OrganizationFieldOption
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, entityID); err != nil {
			return err
		}
		if err := CheckDesignManager(tx, entityID, manager.UID, manager.IsSuper); err != nil {
			return err
		}
		draft, err := GetDesignDraft(tx, entityID)
		if err != nil {
			return err
		}
		if draft == nil {
			return ErrDesignDraftRequired
		}
		if draft.Revision != revision {
			return &DraftConflict{Current: *draft}
		}
		snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		principal, err := draftSimulationPrincipal(tx, manager, identityUID)
		if err != nil {
			return err
		}
		if len(childID) > 0 && childID[0] > 0 {
			snapshot, err = draftChildSnapshot(tx, snapshot, childID[0], principal)
			if err != nil {
				return err
			}
		}
		policy, allowed, err := draftSnapshotPolicy(tx, snapshot, principal, "can_view")
		if err != nil {
			return err
		}
		if !allowed {
			return ErrNoPermission
		}
		for _, field := range snapshot.Fields {
			if field.ID == fieldID && field.Status == model.FieldStatusEnabled && policy.CanRead(field.Field) {
				result, err = organizationFieldOptions(tx, field, principal.DeptID)
				return err
			}
		}
		return ErrNoPermission
	})
	return result, err
}

// resolveOrganizationLabels enriches authorized records with presentation-only
// labels for managed organization fields, including historical inactive IDs.
func resolveOrganizationLabels(db *gorm.DB, fields []model.EntityField, rows []map[string]any) error {
	users, departments := map[int64]bool{}, map[int64]bool{}
	for _, field := range fields {
		if !managedOrganization(field) {
			continue
		}
		for _, row := range rows {
			ids, err := organizationValueIDs(field, row[field.Field])
			if err != nil {
				continue
			}
			for _, id := range ids {
				if field.Type == "member" {
					users[id] = true
				} else {
					departments[id] = true
				}
			}
		}
	}
	if len(users) == 0 && len(departments) == 0 {
		return nil
	}
	userLabels, departmentLabels := map[int64]string{}, map[int64]string{}
	if len(users) > 0 {
		ids := make([]int64, 0, len(users))
		for id := range users {
			ids = append(ids, id)
		}
		var people []model.User
		if err := db.Select("id", "nickname", "username", "status").Where("id IN ?", ids).Find(&people).Error; err != nil {
			return err
		}
		for _, person := range people {
			label := person.Nickname + "（" + person.Username + "）"
			if person.Status != model.UserStatusEnabled {
				label += "（已停用）"
			}
			userLabels[person.ID] = label
		}
	}
	if len(departments) > 0 {
		var depts []model.Dept
		if err := db.Select("id", "name", "parent_id", "status").Find(&depts).Error; err != nil {
			return err
		}
		byID := make(map[int64]model.Dept, len(depts))
		for _, dept := range depts {
			byID[dept.ID] = dept
		}
		for id := range departments {
			if dept, ok := byID[id]; ok {
				label := organizationPathLabel(organizationPath(byID, id))
				if dept.Status != 1 {
					label += "（已停用）"
				}
				departmentLabels[id] = label
			}
		}
	}
	for _, row := range rows {
		labels := map[string]any{}
		for _, field := range fields {
			if !managedOrganization(field) {
				continue
			}
			ids, err := organizationValueIDs(field, row[field.Field])
			if err != nil || len(ids) == 0 {
				continue
			}
			names := make([]string, 0, len(ids))
			for _, id := range ids {
				name := departmentLabels[id]
				if field.Type == "member" {
					name = userLabels[id]
				}
				if name == "" {
					name = strconv.FormatInt(id, 10)
				}
				names = append(names, name)
			}
			labels[field.Field] = names
		}
		if len(labels) > 0 {
			row["__organization_labels"] = labels
		}
	}
	return nil
}
