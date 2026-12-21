package system

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	// ErrDeptNotFound 部门不存在。
	ErrDeptNotFound = errors.New("部门不存在")
	// ErrDeptNameRequired 部门名称不能为空。
	ErrDeptNameRequired = errors.New("部门名称不能为空")
	// ErrDeptParentNotFound 上级部门不存在。
	ErrDeptParentNotFound = errors.New("上级部门不存在")
	// ErrDeptParentCycle 部门上级不能指向自身或后代。
	ErrDeptParentCycle = errors.New("部门上级不能指向自身或后代")
	// ErrDeptHasChildren 部门存在子部门，不能删除。
	ErrDeptHasChildren = errors.New("部门存在子部门，不能删除")
	// ErrDeptHasUsers 部门下存在用户，不能删除。
	ErrDeptHasUsers = errors.New("部门下存在用户，不能删除")
	// ErrLeaderNotFound 部门负责人不存在。
	ErrLeaderNotFound = errors.New("负责人不存在")
)

// DeptDTO 部门返回结构。
type DeptDTO struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	ParentID   int64     `json:"parent_id"`
	Sort       int       `json:"sort"`
	Status     int       `json:"status"`
	LeaderUID  int64     `json:"leader_uid"`
	CreateTime time.Time `json:"create_time"`
	UpdateTime time.Time `json:"update_time"`
}

// CreateDeptInput 新建部门入参。
type CreateDeptInput struct {
	Name      string `json:"name"`
	ParentID  int64  `json:"parent_id"`
	Sort      int    `json:"sort"`
	LeaderUID int64  `json:"leader_uid"`
}

// UpdateDeptInput 更新部门入参（指针字段为 nil 表示不修改）。
type UpdateDeptInput struct {
	Name      *string `json:"name"`
	ParentID  *int64  `json:"parent_id"`
	Sort      *int    `json:"sort"`
	Status    *int    `json:"status"`
	LeaderUID *int64  `json:"leader_uid"`
}

func deptToDTO(d model.Dept) DeptDTO {
	return DeptDTO{
		ID:         d.ID,
		Name:       d.Name,
		ParentID:   d.ParentID,
		Sort:       d.Sort,
		Status:     d.Status,
		LeaderUID:  d.LeaderUID,
		CreateTime: d.CreateTime,
		UpdateTime: d.UpdateTime,
	}
}

// ValidateDeptParent 校验部门上级：不能指向自身或后代，且上级必须存在。
func ValidateDeptParent(depts []model.Dept, deptID, parentID int64) error {
	if parentID == 0 {
		return nil
	}
	if deptID != 0 && parentID == deptID {
		return ErrDeptParentCycle
	}
	byID := make(map[int64]model.Dept, len(depts))
	for _, d := range depts {
		byID[d.ID] = d
	}
	if _, ok := byID[parentID]; !ok {
		return ErrDeptParentNotFound
	}
	cur := parentID
	seen := make(map[int64]struct{})
	for cur != 0 {
		if deptID != 0 && cur == deptID {
			return ErrDeptParentCycle
		}
		if _, ok := seen[cur]; ok {
			return ErrDeptParentCycle
		}
		seen[cur] = struct{}{}
		parent, ok := byID[cur]
		if !ok {
			break
		}
		cur = parent.ParentID
	}
	return nil
}

func ensureDeptExists(db *gorm.DB, id int64) error {
	var count int64
	if err := db.Model(&model.Dept{}).Where("id = ?", id).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return ErrDeptNotFound
	}
	return nil
}

func ensureUserExists(db *gorm.DB, id int64) error {
	var count int64
	if err := db.Model(&model.User{}).Where("id = ?", id).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return ErrLeaderNotFound
	}
	return nil
}

func loadAllDepts(db *gorm.DB) ([]model.Dept, error) {
	var depts []model.Dept
	if err := db.Order("sort asc, id asc").Find(&depts).Error; err != nil {
		return nil, err
	}
	return depts, nil
}

// ListDepts 部门列表（按 sort,id 升序，前端自行组树）。
func ListDepts(db *gorm.DB) ([]DeptDTO, error) {
	var depts []model.Dept
	if err := db.Order("sort asc, id asc").Find(&depts).Error; err != nil {
		return nil, err
	}
	list := make([]DeptDTO, 0, len(depts))
	for _, d := range depts {
		list = append(list, deptToDTO(d))
	}
	return list, nil
}

// CreateDept 新建部门（仅超管）。
func CreateDept(db *gorm.DB, actor Actor, in CreateDeptInput) (DeptDTO, error) {
	if err := requireSuper(actor); err != nil {
		return DeptDTO{}, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return DeptDTO{}, ErrDeptNameRequired
	}
	if in.ParentID < 0 {
		return DeptDTO{}, ErrInvalidParentID
	}
	if in.LeaderUID < 0 {
		return DeptDTO{}, ErrInvalidLeaderID
	}

	var dto DeptDTO
	err := db.Transaction(func(tx *gorm.DB) error {
		all, err := loadAllDepts(tx)
		if err != nil {
			return err
		}
		if err := ValidateDeptParent(all, 0, in.ParentID); err != nil {
			return err
		}
		if in.LeaderUID > 0 {
			if err := ensureUserExists(tx, in.LeaderUID); err != nil {
				return err
			}
		}
		dept := model.Dept{
			Name:      in.Name,
			ParentID:  in.ParentID,
			Sort:      in.Sort,
			Status:    statusEnabled,
			LeaderUID: in.LeaderUID,
		}
		if err := tx.Create(&dept).Error; err != nil {
			return err
		}
		if err := auditAddTx(tx, model.Dept{}.TableName(), dept.ID, actor.UID, "record", dept.Name); err != nil {
			return err
		}
		dto = deptToDTO(dept)
		return nil
	})
	if err != nil {
		return DeptDTO{}, err
	}
	return dto, nil
}

// UpdateDept 更新部门（仅超管）。
func UpdateDept(db *gorm.DB, actor Actor, id int64, in UpdateDeptInput) (DeptDTO, error) {
	if err := requireSuper(actor); err != nil {
		return DeptDTO{}, err
	}
	if id <= 0 {
		return DeptDTO{}, ErrDeptNotFound
	}
	var name *string
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" {
			return DeptDTO{}, ErrDeptNameRequired
		}
		name = &trimmed
	}
	if in.Status != nil {
		if err := ValidateStatus(*in.Status); err != nil {
			return DeptDTO{}, err
		}
	}
	if in.ParentID != nil && *in.ParentID < 0 {
		return DeptDTO{}, ErrInvalidParentID
	}
	if in.LeaderUID != nil && *in.LeaderUID < 0 {
		return DeptDTO{}, ErrInvalidLeaderID
	}

	var dto DeptDTO
	err := db.Transaction(func(tx *gorm.DB) error {
		var dept model.Dept
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&dept, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrDeptNotFound
			}
			return err
		}
		all, err := loadAllDepts(tx)
		if err != nil {
			return err
		}
		if in.ParentID != nil {
			if err := ValidateDeptParent(all, dept.ID, *in.ParentID); err != nil {
				return err
			}
		}
		if in.LeaderUID != nil && *in.LeaderUID > 0 {
			if err := ensureUserExists(tx, *in.LeaderUID); err != nil {
				return err
			}
		}

		updates := map[string]any{}
		changes := make([]fieldChange, 0, 5)
		if name != nil && *name != dept.Name {
			updates["name"] = *name
			changes = append(changes, fieldChange{Field: "name", Old: dept.Name, New: *name})
		}
		if in.ParentID != nil && *in.ParentID != dept.ParentID {
			updates["parent_id"] = *in.ParentID
			changes = append(changes, fieldChange{
				Field: "parent_id",
				Old:   strconv.FormatInt(dept.ParentID, 10),
				New:   strconv.FormatInt(*in.ParentID, 10),
			})
		}
		if in.Sort != nil && *in.Sort != dept.Sort {
			updates["sort"] = *in.Sort
			changes = append(changes, fieldChange{
				Field: "sort",
				Old:   strconv.Itoa(dept.Sort),
				New:   strconv.Itoa(*in.Sort),
			})
		}
		if in.Status != nil && *in.Status != dept.Status {
			updates["status"] = *in.Status
			changes = append(changes, fieldChange{
				Field: "status",
				Old:   strconv.Itoa(dept.Status),
				New:   strconv.Itoa(*in.Status),
			})
		}
		if in.LeaderUID != nil && *in.LeaderUID != dept.LeaderUID {
			updates["leader_uid"] = *in.LeaderUID
			changes = append(changes, fieldChange{
				Field: "leader_uid",
				Old:   strconv.FormatInt(dept.LeaderUID, 10),
				New:   strconv.FormatInt(*in.LeaderUID, 10),
			})
		}
		if len(updates) > 0 {
			updates["update_time"] = time.Now()
			if err := tx.Model(&dept).Updates(updates).Error; err != nil {
				return err
			}
		}
		if err := auditChangesTx(tx, model.Dept{}.TableName(), dept.ID, actor.UID, changes); err != nil {
			return err
		}
		if err := tx.First(&dept, id).Error; err != nil {
			return err
		}
		dto = deptToDTO(dept)
		return nil
	})
	if err != nil {
		return DeptDTO{}, err
	}
	return dto, nil
}

// DeleteDept 删除部门（仅超管；存在子部门或用户时禁止删除）。
func DeleteDept(db *gorm.DB, actor Actor, id int64) error {
	if err := requireSuper(actor); err != nil {
		return err
	}
	if id <= 0 {
		return ErrDeptNotFound
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var dept model.Dept
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&dept, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrDeptNotFound
			}
			return err
		}
		var childCount int64
		if err := tx.Model(&model.Dept{}).Where("parent_id = ?", id).Count(&childCount).Error; err != nil {
			return err
		}
		if childCount > 0 {
			return ErrDeptHasChildren
		}
		var userCount int64
		if err := tx.Model(&model.User{}).Where("dept_id = ?", id).Count(&userCount).Error; err != nil {
			return err
		}
		if userCount > 0 {
			return ErrDeptHasUsers
		}
		if err := tx.Delete(&dept).Error; err != nil {
			return err
		}
		return auditDeleteTx(tx, model.Dept{}.TableName(), dept.ID, actor.UID, "record", dept.Name)
	})
}
