package entity

import (
	"encoding/json"
	"fmt"

	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"

	"gorm.io/gorm"
)

// DraftSimulationInput carries only transient values for a saved draft.
type DraftSimulationInput struct {
	PermissionsOnly  bool                 `json:"permissions_only"`
	IdentityUID      int64                `json:"identity_uid"`
	ExpectedRevision int64                `json:"expected_revision"`
	Sample           map[string]any       `json:"sample"`
	Details          []MasterDetailChange `json:"details"`
	FixedTime        string               `json:"fixed_time"`
}

// DraftSimulationResult returns evaluated values and validation without saving data.
type DraftSimulationResult struct {
	DetailFieldAccess map[int64]map[string]string `json:"detail_field_access"`
	DetailCanCreate   map[int64]bool              `json:"detail_can_create"`
	FieldAccess       map[string]string           `json:"field_access"`
	CanCreate         bool                        `json:"can_create"`
	IdentityUID       int64                       `json:"identity_uid"`
	Values            map[string]any              `json:"values"`
	Validation        design.Result               `json:"validation"`
	FixedTime         string                      `json:"fixed_time"`
}

// SimulateDesignDraft evaluates a saved draft under the manager or an explicitly selected identity.
func SimulateDesignDraft(db *gorm.DB, id int64, actor SimulationActor, input DraftSimulationInput) (*DraftSimulationResult, error) {
	if !actor.IsSuper {
		return nil, ErrNoPermission
	}
	now, err := simulationFixedTime(input.FixedTime)
	if err != nil {
		return nil, err
	}
	result := &DraftSimulationResult{Values: map[string]any{}, FixedTime: now.Format("2006-01-02T15:04:05Z07:00")}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := LockEntityDesign(tx, id); err != nil {
			return err
		}
		if err := CheckDesignManager(tx, id, actor.UID, actor.IsSuper); err != nil {
			return err
		}
		draft, err := GetDesignDraft(tx, id)
		if err != nil {
			return err
		}
		if draft == nil {
			return ErrDesignDraftRequired
		}
		if draft.Revision != input.ExpectedRevision {
			return &DraftConflict{Current: *draft}
		}
		snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		principal, err := draftSimulationPrincipal(tx, RelationPreviewPrincipal{UID: actor.UID, DeptID: actor.DeptID, IsSuper: actor.IsSuper}, input.IdentityUID)
		if err != nil {
			return err
		}
		result.IdentityUID = principal.UID
		creation, canCreate, err := draftSnapshotPolicy(tx, snapshot, principal, "can_create")
		if err != nil {
			return err
		}
		viewing, canView, err := draftSnapshotPolicy(tx, snapshot, principal, "can_view")
		if err != nil {
			return err
		}
		policy := intersectRuntimeFieldPolicies(creation, viewing)
		result.CanCreate = canCreate && canView
		result.FieldAccess = map[string]string{}
		if canView && EntityTitleReadable(viewing, snapshot.Entity, snapshot.Fields) {
			result.FieldAccess["title"] = FieldAccessRead
			if canCreate && EntityTitleReadable(creation, snapshot.Entity, snapshot.Fields) {
				result.FieldAccess["title"] = FieldAccessEdit
			}
		} else {
			result.FieldAccess["title"] = FieldAccessHidden
		}
		for _, field := range snapshot.Fields {
			access := FieldAccessHidden
			if canView && viewing.CanRead(field.Field) {
				access = FieldAccessRead
				if canCreate && creation.CanWrite(field.Field) {
					access = FieldAccessEdit
				}
			}
			result.FieldAccess[field.Field] = access
		}
		if input.PermissionsOnly {
			result.DetailFieldAccess, result.DetailCanCreate, err = draftChildAccess(tx, snapshot, principal)
			if err != nil {
				return err
			}
		}
		if !result.CanCreate {
			result.Validation = design.NormalizeResult([]design.Issue{{Rule: "draft.permission", Severity: design.SeverityError, Step: "runtime", EntityID: id, Message: "所选身份没有新增或查看权限"}})
			return nil
		}
		if input.PermissionsOnly {
			result.Validation = design.NormalizeResult(nil)
			return nil
		}
		if err := rejectComputedFieldPatch(snapshot.Fields, input.Sample); err != nil {
			return err
		}
		fields := fieldIndex(snapshot.Fields)
		for code := range input.Sample {
			if code == "title" {
				if !EntityTitleReadable(policy, snapshot.Entity, snapshot.Fields) {
					return ErrNoPermission
				}
				continue
			}
			field, exists := fields[code]
			if !policy.CanWrite(code) {
				return ErrNoPermission
			}
			if !exists || field.Status != model.FieldStatusEnabled || (!IsRuleWritableField(field) && field.Type != "signature") || field.Type == "attachment" {
				return fmt.Errorf("%w：%s 不允许在试填中写入", ErrValidateFailed, code)
			}
		}
		tx = apptime.WithDB(tx, now)
		if err := checkOwnedSubtableRevisions(tx, snapshot); err != nil {
			return err
		}
		if len(snapshot.OwnedSubtables) > 0 {
			tx = withOwnedDesignOverrides(tx, snapshot.OwnedSubtables)
		}
		detail := &snapshot.EntityDetail
		variables, err := RuleVariablesAt(tx, principal.UID, principal.DeptID, now)
		if err != nil {
			return err
		}
		detail.sampleContext = &detailSampleContext{now: now, variables: variables, rules: snapshot.Rules, hasLookup: true}
		// Temporary relation IDs are remapped only in this local copy. The shared
		// detail sample evaluator expects positive identifiers.
		nextID := int64(1)
		for _, relation := range detail.Relations {
			if relation.ID >= nextID {
				nextID = relation.ID + 1
			}
		}
		for i := range detail.Relations {
			if detail.Relations[i].ID >= 0 {
				continue
			}
			old := detail.Relations[i].ID
			detail.Relations[i].ID = nextID
			for j := range input.Details {
				if input.Details[j].RelationID == old {
					input.Details[j].RelationID = nextID
				}
			}
			nextID++
		}
		detail, err = WithDetailSamples(tx, detail, policy, input.Details, principal.UID, principal.DeptID, principal.IsSuper, actor.UID, actor.IsSuper, now, nil)
		if err != nil {
			return err
		}
		values := prepareCreateValues(detail.Fields, input.Sample, principal.UID, principal.DeptID, now)
		// Preview accepts only transient drawn strokes; no personal archive or
		// immutable snapshot is accessed or written by a draft simulation.
		for _, field := range detail.Fields {
			if field.Type != "signature" || isEmpty(values[field.Field]) {
				continue
			}
			raw, err := json.Marshal(values[field.Field])
			if err != nil {
				return err
			}
			var intent SignatureIntent
			if err := json.Unmarshal(raw, &intent); err != nil || intent.Source != "drawn" {
				return fieldValidationError(field.Label, "试填仅支持现场手写签名")
			}
			if _, err := renderSignature(intent.Strokes); err != nil {
				return err
			}
			values[field.Field] = int64(1)
		}
		values, err = EvaluateEntityValues(tx, detail, policy, values, principal.UID, principal.DeptID, principal.IsSuper, nil)
		if err != nil {
			return err
		}
		if err := validateLookupReferencesForRelations(tx, detail.Relations, detail.Fields, principal.UID, principal.DeptID, principal.IsSuper, values); err != nil {
			return err
		}
		if err := validateOrganizationValues(tx, detail.Fields, values, nil, principal.DeptID); err != nil {
			return err
		}
		issues := make([]design.Issue, 0)
		for _, field := range detail.Fields {
			if !policy.CanRead(field.Field) || field.Status != model.FieldStatusEnabled || field.Type == "serial" || field.Type == "masterDetail" || field.Type == "attachment" {
				continue
			}
			if err := validateNewChoices(&field, values[field.Field], nil); err != nil {
				issues = append(issues, design.Issue{Rule: "draft.choice_invalid", Severity: design.SeverityError, Step: "runtime", EntityID: id, FieldID: field.ID, Field: field.Field, Message: err.Error()})
			}
			if err := validateFieldValue(&field, values[field.Field]); err != nil {
				issues = append(issues, design.Issue{Rule: "draft.field_invalid", Severity: design.SeverityError, Step: "runtime", EntityID: id, FieldID: field.ID, Field: field.Field, Message: err.Error()})
			}
			result.Values[field.Field] = values[field.Field]
		}
		result.Validation = design.NormalizeResult(issues)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
