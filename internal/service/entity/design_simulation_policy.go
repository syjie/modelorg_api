package entity

import (
	"errors"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

// draftSimulationPrincipal resolves a requested identity without changing the
// authenticated manager or trusting client-supplied roles.
func draftSimulationPrincipal(db *gorm.DB, actor RelationPreviewPrincipal, identityUID int64) (RelationPreviewPrincipal, error) {
	if identityUID == 0 || identityUID == actor.UID {
		return actor, nil
	}
	if !actor.IsSuper {
		return RelationPreviewPrincipal{}, ErrNoPermission
	}
	var user model.User
	if err := db.First(&user, identityUID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return RelationPreviewPrincipal{}, ErrNoPermission
		}
		return RelationPreviewPrincipal{}, err
	}
	if user.Status != model.UserStatusEnabled {
		return RelationPreviewPrincipal{}, ErrNoPermission
	}
	return RelationPreviewPrincipal{UID: user.ID, DeptID: user.DeptID, IsSuper: user.IsSuper}, nil
}

func draftSnapshotPolicy(db *gorm.DB, snapshot *DesignSnapshot, principal RelationPreviewPrincipal, operation string) (RuntimeFieldPolicy, bool, error) {
	if principal.IsSuper {
		return RuntimeFieldPolicy{}, true, nil
	}
	roles, err := UserRoleIDs(db, principal.UID)
	if err != nil {
		return RuntimeFieldPolicy{}, false, err
	}
	eligible := map[int64]bool{}
	for _, id := range roles {
		if len(snapshot.Acls) == 0 {
			eligible[id] = true
			continue
		}
		for _, acl := range snapshot.Acls {
			if acl.RoleID != id {
				continue
			}
			granted := acl.CanView
			switch operation {
			case "can_create":
				granted = acl.CanCreate
			case "can_edit":
				granted = acl.CanEdit
			}
			if granted {
				eligible[id] = true
			}
		}
	}
	allowed := len(snapshot.Acls) == 0 || len(eligible) > 0
	if !snapshot.Entity.FieldAclEnabled {
		return RuntimeFieldPolicy{}, allowed, nil
	}
	policy := RuntimeFieldPolicy{Restricts: true, Access: map[string]string{}}
	for _, field := range snapshot.Fields {
		policy.Access[field.Field] = FieldAccessHidden
		for _, grant := range snapshot.FieldACLs {
			if grant.FieldID != field.ID || !eligible[grant.RoleID] {
				continue
			}
			if grant.Access == FieldAccessEdit || grant.Access == FieldAccessRead && policy.Access[field.Field] == FieldAccessHidden {
				policy.Access[field.Field] = grant.Access
			}
		}
	}
	return restrictFormulaFieldAccess(policy, snapshot.Fields), allowed, nil
}

// draftChildSnapshot only exposes children referenced by a readable master field.
func draftChildSnapshot(db *gorm.DB, parent *DesignSnapshot, childID int64, principal RelationPreviewPrincipal) (*DesignSnapshot, error) {
	policy, allowed, err := draftSnapshotPolicy(db, parent, principal, "can_view")
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, ErrNoPermission
	}
	for _, relation := range parent.Relations {
		if !IsMasterDetailRelationType(relation.Type) || relation.TargetEntityID != childID {
			continue
		}
		for _, field := range parent.Fields {
			if field.ID != relation.FieldID || field.Status != model.FieldStatusEnabled || !policy.CanRead(field.Field) {
				continue
			}
			for _, child := range parent.OwnedSubtables {
				if child.EntityID == childID {
					if err := checkOwnedSubtableRevisions(db, parent); err != nil {
						return nil, err
					}
					return child.Design, nil
				}
			}
			return currentDesignSnapshot(db, childID)
		}
	}
	return nil, ErrNoPermission
}

func draftChildAccess(db *gorm.DB, parent *DesignSnapshot, principal RelationPreviewPrincipal) (map[int64]map[string]string, map[int64]bool, error) {
	fields, allowed := map[int64]map[string]string{}, map[int64]bool{}
	for _, relation := range parent.Relations {
		if !IsMasterDetailRelationType(relation.Type) || relation.TargetEntityID <= 0 {
			continue
		}
		child, err := draftChildSnapshot(db, parent, relation.TargetEntityID, principal)
		if errors.Is(err, ErrNoPermission) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		read, viewOK, err := draftSnapshotPolicy(db, child, principal, "can_view")
		if err != nil {
			return nil, nil, err
		}
		write, writeOK, err := draftSnapshotPolicy(db, child, principal, "can_create")
		if err != nil {
			return nil, nil, err
		}
		fields[relation.ID] = map[string]string{}
		allowed[relation.ID] = viewOK && writeOK
		for _, field := range child.Fields {
			access := FieldAccessHidden
			if viewOK && read.CanRead(field.Field) {
				access = FieldAccessRead
				if writeOK && write.CanWrite(field.Field) {
					access = FieldAccessEdit
				}
			}
			fields[relation.ID][field.Field] = access
		}
	}
	return fields, allowed, nil
}
