package system

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	// ErrMenuNotFound 菜单不存在。
	ErrMenuNotFound = errors.New("菜单不存在")
	// ErrMenuTitleRequired 菜单名称不能为空。
	ErrMenuTitleRequired = errors.New("菜单名称不能为空")
	// ErrMenuParentNotFound 上级菜单不存在。
	ErrMenuParentNotFound = errors.New("上级菜单不存在")
	// ErrMenuParentCycle 菜单上级不能指向自身或后代。
	ErrMenuParentCycle = errors.New("菜单上级不能指向自身或后代")
	// ErrMenuHasChildren 菜单存在子菜单，不能删除。
	ErrMenuHasChildren = errors.New("菜单存在子菜单，不能删除")
	// ErrMenuTargetTypeInvalid 菜单目标类型不合法。
	ErrMenuTargetTypeInvalid = errors.New("菜单目标类型不合法")
	// ErrMenuTargetRequired 菜单目标不能为空。
	ErrMenuTargetRequired = errors.New("菜单目标不能为空")
	// ErrMenuTargetNotAllowed 菜单目标配置与目标类型不匹配。
	ErrMenuTargetNotAllowed = errors.New("菜单目标配置不合法")
	// ErrMenuPageUnknown 内置页面标识不在允许集合内。
	ErrMenuPageUnknown = errors.New("内置页面不存在")
	// ErrMenuTargetUnavailable 菜单目标不存在或未发布。
	ErrMenuTargetUnavailable = errors.New("菜单目标不存在或未发布")
)

var builtInMenuPagePaths = map[string]string{
	model.MenuPageWorkbench: "/app",
	model.MenuPageTasks:     "/app/tasks",
	model.MenuPageMessages:  "/app/messages",
	model.MenuPageSettings:  "/app/settings",
}

// MenuDTO 菜单返回结构（树形）。
type MenuDTO struct {
	ID         int64     `json:"id"`
	ParentID   int64     `json:"parent_id"`
	Title      string    `json:"title"`
	Path       string    `json:"path"`
	TargetType string    `json:"target_type"`
	TargetID   int64     `json:"target_id"`
	TargetKey  string    `json:"target_key"`
	Icon       string    `json:"icon"`
	Sort       int       `json:"sort"`
	Status     int       `json:"status"`
	Children   []MenuDTO `json:"children,omitempty"`
}

// CreateMenuInput 新建菜单入参。
type CreateMenuInput struct {
	ParentID   int64  `json:"parent_id"`
	Title      string `json:"title"`
	TargetType string `json:"target_type"`
	TargetID   int64  `json:"target_id"`
	TargetKey  string `json:"target_key"`
	Icon       string `json:"icon"`
	Sort       int    `json:"sort"`
	Status     *int   `json:"status"`
}

// UpdateMenuInput 更新菜单入参（指针字段为 nil 表示不修改）。
type UpdateMenuInput struct {
	ParentID   *int64  `json:"parent_id"`
	Title      *string `json:"title"`
	TargetType *string `json:"target_type"`
	TargetID   *int64  `json:"target_id"`
	TargetKey  *string `json:"target_key"`
	Icon       *string `json:"icon"`
	Sort       *int    `json:"sort"`
	Status     *int    `json:"status"`
}

func menuToDTO(m model.Menu) MenuDTO {
	return MenuDTO{
		ID:         m.ID,
		ParentID:   m.ParentID,
		Title:      m.Title,
		Path:       m.Path,
		TargetType: m.TargetType,
		TargetID:   m.TargetID,
		TargetKey:  m.TargetKey,
		Icon:       m.Icon,
		Sort:       m.Sort,
		Status:     m.Status,
	}
}

// DeriveMenuPath 按结构化目标派生应用端路由，禁止配置页自由填写路径。
func DeriveMenuPath(targetType string, targetID int64, targetKey string) (string, error) {
	switch targetType {
	case model.MenuTargetTypeGroup:
		if targetID != 0 || targetKey != "" {
			return "", ErrMenuTargetNotAllowed
		}
		return "", nil
	case model.MenuTargetTypePage:
		if targetID != 0 {
			return "", ErrMenuTargetNotAllowed
		}
		path, ok := builtInMenuPagePaths[targetKey]
		if !ok {
			return "", ErrMenuPageUnknown
		}
		return path, nil
	case model.MenuTargetTypeEntity:
		if targetKey != "" {
			return "", ErrMenuTargetNotAllowed
		}
		if targetID <= 0 {
			return "", ErrMenuTargetRequired
		}
		return fmt.Sprintf("/app/entities/%d", targetID), nil
	case model.MenuTargetTypeFlow:
		if targetKey != "" {
			return "", ErrMenuTargetNotAllowed
		}
		if targetID <= 0 {
			return "", ErrMenuTargetRequired
		}
		return fmt.Sprintf("/app/flows/%d/start", targetID), nil
	default:
		return "", ErrMenuTargetTypeInvalid
	}
}

func normalizeMenuTarget(db *gorm.DB, targetType string, targetID int64, targetKey string, checkAvailability bool) (string, int64, string, string, error) {
	targetType = strings.ToLower(strings.TrimSpace(targetType))
	targetKey = strings.TrimSpace(targetKey)
	path, err := DeriveMenuPath(targetType, targetID, targetKey)
	if err != nil {
		return "", 0, "", "", err
	}
	if !checkAvailability {
		return targetType, targetID, targetKey, path, nil
	}
	switch targetType {
	case model.MenuTargetTypeEntity:
		var e model.Entity
		if err := db.Select("id", "status", "is_system", "owner_entity_id").First(&e, targetID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return "", 0, "", "", ErrMenuTargetUnavailable
			}
			return "", 0, "", "", err
		}
		if e.IsSystem || e.OwnerEntityID != nil || e.Status != model.EntityStatusPublished {
			return "", 0, "", "", ErrMenuTargetUnavailable
		}
	case model.MenuTargetTypeFlow:
		var flow model.FlowDefinition
		if err := db.Select("id", "status").First(&flow, targetID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return "", 0, "", "", ErrMenuTargetUnavailable
			}
			return "", 0, "", "", err
		}
		if flow.Status != model.FlowStatusPublished {
			return "", 0, "", "", ErrMenuTargetUnavailable
		}
	}
	return targetType, targetID, targetKey, path, nil
}

func sortMenus(menus []model.Menu) {
	sort.SliceStable(menus, func(i, j int) bool {
		if menus[i].Sort != menus[j].Sort {
			return menus[i].Sort < menus[j].Sort
		}
		return menus[i].ID < menus[j].ID
	})
}

// ValidateMenuParent 校验菜单上级：不能指向自身或后代，且上级必须存在。
func ValidateMenuParent(menus []model.Menu, menuID, parentID int64) error {
	if parentID == 0 {
		return nil
	}
	if menuID != 0 && parentID == menuID {
		return ErrMenuParentCycle
	}
	byID := make(map[int64]model.Menu, len(menus))
	for _, m := range menus {
		byID[m.ID] = m
	}
	if _, ok := byID[parentID]; !ok {
		return ErrMenuParentNotFound
	}
	cur := parentID
	seen := make(map[int64]struct{})
	for cur != 0 {
		if menuID != 0 && cur == menuID {
			return ErrMenuParentCycle
		}
		if _, ok := seen[cur]; ok {
			return ErrMenuParentCycle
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

// BuildMenuTree 由扁平菜单构建树（同级按 sort,id 升序；空输入返回 []）。
func BuildMenuTree(menus []model.Menu) []MenuDTO {
	sorted := append([]model.Menu(nil), menus...)
	sortMenus(sorted)

	type treeNode struct {
		dto      MenuDTO
		children []*treeNode
	}
	nodes := make(map[int64]*treeNode, len(sorted))
	ordered := make([]*treeNode, 0, len(sorted))
	for _, m := range sorted {
		node := &treeNode{dto: menuToDTO(m)}
		nodes[m.ID] = node
		ordered = append(ordered, node)
	}
	roots := make([]*treeNode, 0)
	for _, node := range ordered {
		parentID := node.dto.ParentID
		if parentID != 0 && parentID != node.dto.ID {
			if parent, ok := nodes[parentID]; ok {
				parent.children = append(parent.children, node)
				continue
			}
		}
		roots = append(roots, node)
	}
	var build func(node *treeNode) MenuDTO
	build = func(node *treeNode) MenuDTO {
		out := node.dto
		if len(node.children) > 0 {
			out.Children = make([]MenuDTO, 0, len(node.children))
			for _, child := range node.children {
				out.Children = append(out.Children, build(child))
			}
		}
		return out
	}
	result := make([]MenuDTO, 0, len(roots))
	for _, root := range roots {
		result = append(result, build(root))
	}
	return result
}

// FilterAuthorizedMenus 过滤普通用户可见菜单：仅启用且已授权菜单，并补齐父级闭包。
func FilterAuthorizedMenus(all []model.Menu, grantedIDs []int64) []model.Menu {
	granted := make(map[int64]struct{}, len(grantedIDs))
	for _, id := range grantedIDs {
		granted[id] = struct{}{}
	}
	byID := make(map[int64]model.Menu, len(all))
	for _, m := range all {
		byID[m.ID] = m
	}
	selected := make(map[int64]struct{})
	for _, m := range all {
		if m.Status != statusEnabled {
			continue
		}
		if _, ok := granted[m.ID]; !ok {
			continue
		}
		selected[m.ID] = struct{}{}
		cur := m.ParentID
		seen := make(map[int64]struct{})
		for cur != 0 {
			if _, ok := seen[cur]; ok {
				break
			}
			seen[cur] = struct{}{}
			parent, ok := byID[cur]
			if !ok {
				break
			}
			selected[parent.ID] = struct{}{}
			cur = parent.ParentID
		}
	}
	out := make([]model.Menu, 0, len(selected))
	for _, m := range all {
		if _, ok := selected[m.ID]; ok {
			out = append(out, m)
		}
	}
	sortMenus(out)
	return out
}

// FilterAvailableMenuTargets 过滤目标实体/流程不存在或已下架停用的叶子菜单。
// activeEntityIDs/activeFlowIDs 只包含已发布目标；分组与内置页面不受影响。
func FilterAvailableMenuTargets(menus []model.Menu, activeEntityIDs, activeFlowIDs map[int64]struct{}) []model.Menu {
	out := make([]model.Menu, 0, len(menus))
	for _, m := range menus {
		switch m.TargetType {
		case model.MenuTargetTypeEntity:
			if _, ok := activeEntityIDs[m.TargetID]; !ok {
				continue
			}
		case model.MenuTargetTypeFlow:
			if _, ok := activeFlowIDs[m.TargetID]; !ok {
				continue
			}
		case model.MenuTargetTypeGroup, model.MenuTargetTypePage:
		default:
			continue
		}
		out = append(out, m)
	}
	return out
}

func pruneEmptyMenuGroups(nodes []MenuDTO) []MenuDTO {
	out := make([]MenuDTO, 0, len(nodes))
	for _, node := range nodes {
		node.Children = pruneEmptyMenuGroups(node.Children)
		if node.TargetType == model.MenuTargetTypeGroup && node.Path == "" && len(node.Children) == 0 {
			continue
		}
		out = append(out, node)
	}
	return out
}

func loadAvailableMenuTargets(db *gorm.DB, menus []model.Menu) ([]model.Menu, error) {
	entityIDs := make([]int64, 0)
	flowIDs := make([]int64, 0)
	seenEntity := make(map[int64]struct{})
	seenFlow := make(map[int64]struct{})
	for _, m := range menus {
		switch m.TargetType {
		case model.MenuTargetTypeEntity:
			if m.TargetID > 0 {
				if _, ok := seenEntity[m.TargetID]; !ok {
					seenEntity[m.TargetID] = struct{}{}
					entityIDs = append(entityIDs, m.TargetID)
				}
			}
		case model.MenuTargetTypeFlow:
			if m.TargetID > 0 {
				if _, ok := seenFlow[m.TargetID]; !ok {
					seenFlow[m.TargetID] = struct{}{}
					flowIDs = append(flowIDs, m.TargetID)
				}
			}
		}
	}
	activeEntities := make(map[int64]struct{}, len(entityIDs))
	if len(entityIDs) > 0 {
		var entities []model.Entity
		if err := db.Select("id", "status").
			Where("id IN ? AND status = ?", entityIDs, model.EntityStatusPublished).
			Find(&entities).Error; err != nil {
			return nil, err
		}
		for _, e := range entities {
			activeEntities[e.ID] = struct{}{}
		}
	}
	activeFlows := make(map[int64]struct{}, len(flowIDs))
	if len(flowIDs) > 0 {
		var flows []model.FlowDefinition
		if err := db.Select("id", "status", "entity_id").
			Where("id IN ? AND status = ?", flowIDs, model.FlowStatusPublished).
			Find(&flows).Error; err != nil {
			return nil, err
		}
		flowEntityIDs := make([]int64, 0, len(flows))
		seenEntity := make(map[int64]struct{}, len(flows))
		for _, flow := range flows {
			if flow.EntityID <= 0 {
				continue
			}
			if _, ok := seenEntity[flow.EntityID]; ok {
				continue
			}
			seenEntity[flow.EntityID] = struct{}{}
			flowEntityIDs = append(flowEntityIDs, flow.EntityID)
		}
		publishedFlowEntities := make(map[int64]struct{}, len(flowEntityIDs))
		if len(flowEntityIDs) > 0 {
			var entities []model.Entity
			if err := db.Select("id", "status").
				Where("id IN ? AND status = ?", flowEntityIDs, model.EntityStatusPublished).
				Find(&entities).Error; err != nil {
				return nil, err
			}
			for _, entity := range entities {
				publishedFlowEntities[entity.ID] = struct{}{}
			}
		}
		for _, f := range flows {
			if _, ok := publishedFlowEntities[f.EntityID]; ok {
				activeFlows[f.ID] = struct{}{}
			}
		}
	}
	return FilterAvailableMenuTargets(menus, activeEntities, activeFlows), nil
}

func ensureMenusExist(db *gorm.DB, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	var count int64
	if err := db.Model(&model.Menu{}).Where("id IN ?", ids).Count(&count).Error; err != nil {
		return err
	}
	if int(count) != len(ids) {
		return ErrMenuNotFound
	}
	return nil
}

func loadAllMenus(db *gorm.DB) ([]model.Menu, error) {
	var menus []model.Menu
	if err := db.Order("sort asc, id asc").Find(&menus).Error; err != nil {
		return nil, err
	}
	return menus, nil
}

func loadUserGrantedMenuIDs(db *gorm.DB, uid int64) ([]int64, error) {
	var roleIDs []int64
	if err := db.Session(&gorm.Session{NewDB: true}).
		Model(&model.Role{}).
		Joins("JOIN ya_user_role ON ya_user_role.role_id = ya_role.id").
		Where("ya_user_role.user_id = ? AND ya_role.status = ?", uid, statusEnabled).
		Pluck("ya_role.id", &roleIDs).Error; err != nil {
		return nil, err
	}
	if len(roleIDs) == 0 {
		return []int64{}, nil
	}
	menuIDs := make([]int64, 0)
	if err := db.Session(&gorm.Session{NewDB: true}).
		Model(&model.RoleMenu{}).
		Where("role_id IN ?", roleIDs).
		Pluck("menu_id", &menuIDs).Error; err != nil {
		return nil, err
	}
	return menuIDs, nil
}

// ListMenuTree 应用端菜单树：隐藏目标已下架/停用的实体与流程叶子，仅返回启用且对当前用户可见的菜单并补齐父级闭包。
func ListMenuTree(db *gorm.DB, actor Actor) ([]MenuDTO, error) {
	all, err := loadAllMenus(db)
	if err != nil {
		return nil, err
	}
	available, err := loadAvailableMenuTargets(db, all)
	if err != nil {
		return nil, err
	}
	if actor.IsSuper {
		visibleIDs := make([]int64, 0, len(available))
		for _, m := range available {
			visibleIDs = append(visibleIDs, m.ID)
		}
		return pruneEmptyMenuGroups(BuildMenuTree(FilterAuthorizedMenus(available, visibleIDs))), nil
	}
	grantedIDs, err := loadUserGrantedMenuIDs(db, actor.UID)
	if err != nil {
		return nil, err
	}
	return pruneEmptyMenuGroups(BuildMenuTree(FilterAuthorizedMenus(available, grantedIDs))), nil
}

// ListAllMenuTree 管理端菜单树（仅超管）：返回全部菜单，保留下架目标和停用菜单供配置与角色授权。
func ListAllMenuTree(db *gorm.DB, actor Actor) ([]MenuDTO, error) {
	if err := requireSuper(actor); err != nil {
		return nil, err
	}
	all, err := loadAllMenus(db)
	if err != nil {
		return nil, err
	}
	return BuildMenuTree(all), nil
}

// CreateMenu 新建菜单（仅超管）。
func CreateMenu(db *gorm.DB, actor Actor, in CreateMenuInput) (MenuDTO, error) {
	if err := requireSuper(actor); err != nil {
		return MenuDTO{}, err
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return MenuDTO{}, ErrMenuTitleRequired
	}
	in.Icon = strings.TrimSpace(in.Icon)
	if in.ParentID < 0 {
		return MenuDTO{}, ErrInvalidParentID
	}
	status := statusEnabled
	if in.Status != nil {
		status = *in.Status
	}
	if err := ValidateStatus(status); err != nil {
		return MenuDTO{}, err
	}
	var dto MenuDTO
	err := db.Transaction(func(tx *gorm.DB) error {
		all, err := loadAllMenus(tx)
		if err != nil {
			return err
		}
		if err := ValidateMenuParent(all, 0, in.ParentID); err != nil {
			return err
		}
		targetType, targetID, targetKey, path, err := normalizeMenuTarget(
			tx, in.TargetType, in.TargetID, in.TargetKey, true,
		)
		if err != nil {
			return err
		}
		menu := model.Menu{
			ParentID:   in.ParentID,
			Title:      in.Title,
			Path:       path,
			TargetType: targetType,
			TargetID:   targetID,
			TargetKey:  targetKey,
			Icon:       in.Icon,
			Sort:       in.Sort,
			Status:     status,
		}
		if err := tx.Create(&menu).Error; err != nil {
			return err
		}
		if err := auditAddTx(tx, model.Menu{}.TableName(), menu.ID, actor.UID, "record", menu.Title); err != nil {
			return err
		}
		if err := auditAddTx(tx, model.Menu{}.TableName(), menu.ID, actor.UID, "target_type", menu.TargetType); err != nil {
			return err
		}
		if err := auditAddTx(tx, model.Menu{}.TableName(), menu.ID, actor.UID, "target_id", strconv.FormatInt(menu.TargetID, 10)); err != nil {
			return err
		}
		if menu.TargetKey != "" {
			if err := auditAddTx(tx, model.Menu{}.TableName(), menu.ID, actor.UID, "target_key", menu.TargetKey); err != nil {
				return err
			}
		}
		if menu.Path != "" {
			if err := auditAddTx(tx, model.Menu{}.TableName(), menu.ID, actor.UID, "path", menu.Path); err != nil {
				return err
			}
		}
		dto = menuToDTO(menu)
		return nil
	})
	if err != nil {
		return MenuDTO{}, err
	}
	return dto, nil
}

// UpdateMenu 更新菜单（仅超管；父级不能指向自身或后代）。
func UpdateMenu(db *gorm.DB, actor Actor, id int64, in UpdateMenuInput) (MenuDTO, error) {
	if err := requireSuper(actor); err != nil {
		return MenuDTO{}, err
	}
	if id <= 0 {
		return MenuDTO{}, ErrMenuNotFound
	}
	var title *string
	if in.Title != nil {
		trimmed := strings.TrimSpace(*in.Title)
		if trimmed == "" {
			return MenuDTO{}, ErrMenuTitleRequired
		}
		title = &trimmed
	}
	var icon *string
	if in.Icon != nil {
		trimmed := strings.TrimSpace(*in.Icon)
		icon = &trimmed
	}
	if in.ParentID != nil && *in.ParentID < 0 {
		return MenuDTO{}, ErrInvalidParentID
	}
	if in.Status != nil {
		if err := ValidateStatus(*in.Status); err != nil {
			return MenuDTO{}, err
		}
	}
	var dto MenuDTO
	err := db.Transaction(func(tx *gorm.DB) error {
		var menu model.Menu
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&menu, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMenuNotFound
			}
			return err
		}
		all, err := loadAllMenus(tx)
		if err != nil {
			return err
		}
		if in.ParentID != nil {
			if err := ValidateMenuParent(all, menu.ID, *in.ParentID); err != nil {
				return err
			}
		}
		effType := menu.TargetType
		effID := menu.TargetID
		effKey := menu.TargetKey
		if in.TargetType != nil {
			effType = strings.ToLower(strings.TrimSpace(*in.TargetType))
		}
		if in.TargetID != nil {
			effID = *in.TargetID
		} else if effType != menu.TargetType && (effType == model.MenuTargetTypeGroup || effType == model.MenuTargetTypePage) {
			effID = 0
		}
		if in.TargetKey != nil {
			effKey = strings.TrimSpace(*in.TargetKey)
		} else if effType != menu.TargetType && (effType == model.MenuTargetTypeGroup || effType == model.MenuTargetTypeEntity || effType == model.MenuTargetTypeFlow) {
			effKey = ""
		}
		targetChanged := effType != menu.TargetType || effID != menu.TargetID || effKey != menu.TargetKey
		newType, newID, newKey, newPath, err := normalizeMenuTarget(tx, effType, effID, effKey, targetChanged)
		if err != nil {
			return err
		}
		updates := map[string]any{}
		changes := make([]fieldChange, 0, 10)
		if in.ParentID != nil && *in.ParentID != menu.ParentID {
			updates["parent_id"] = *in.ParentID
			changes = append(changes, fieldChange{
				Field: "parent_id",
				Old:   strconv.FormatInt(menu.ParentID, 10),
				New:   strconv.FormatInt(*in.ParentID, 10),
			})
		}
		if title != nil && *title != menu.Title {
			updates["title"] = *title
			changes = append(changes, fieldChange{Field: "title", Old: menu.Title, New: *title})
		}
		if newType != menu.TargetType {
			updates["target_type"] = newType
			changes = append(changes, fieldChange{Field: "target_type", Old: menu.TargetType, New: newType})
		}
		if newID != menu.TargetID {
			updates["target_id"] = newID
			changes = append(changes, fieldChange{
				Field: "target_id",
				Old:   strconv.FormatInt(menu.TargetID, 10),
				New:   strconv.FormatInt(newID, 10),
			})
		}
		if newKey != menu.TargetKey {
			updates["target_key"] = newKey
			changes = append(changes, fieldChange{Field: "target_key", Old: menu.TargetKey, New: newKey})
		}
		if newPath != menu.Path {
			updates["path"] = newPath
			changes = append(changes, fieldChange{Field: "path", Old: menu.Path, New: newPath})
		}
		if icon != nil && *icon != menu.Icon {
			updates["icon"] = *icon
			changes = append(changes, fieldChange{Field: "icon", Old: menu.Icon, New: *icon})
		}
		if in.Sort != nil && *in.Sort != menu.Sort {
			updates["sort"] = *in.Sort
			changes = append(changes, fieldChange{
				Field: "sort",
				Old:   strconv.Itoa(menu.Sort),
				New:   strconv.Itoa(*in.Sort),
			})
		}
		if in.Status != nil && *in.Status != menu.Status {
			updates["status"] = *in.Status
			changes = append(changes, fieldChange{
				Field: "status",
				Old:   strconv.Itoa(menu.Status),
				New:   strconv.Itoa(*in.Status),
			})
		}
		if len(updates) > 0 {
			updates["update_time"] = time.Now()
			if err := tx.Model(&menu).Updates(updates).Error; err != nil {
				return err
			}
		}
		if err := auditChangesTx(tx, model.Menu{}.TableName(), menu.ID, actor.UID, changes); err != nil {
			return err
		}
		if err := tx.First(&menu, id).Error; err != nil {
			return err
		}
		dto = menuToDTO(menu)
		return nil
	})
	if err != nil {
		return MenuDTO{}, err
	}
	return dto, nil
}

// DeleteMenu 删除菜单（仅超管；存在子菜单时禁止删除）。
func DeleteMenu(db *gorm.DB, actor Actor, id int64) error {
	if err := requireSuper(actor); err != nil {
		return err
	}
	if id <= 0 {
		return ErrMenuNotFound
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var menu model.Menu
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&menu, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMenuNotFound
			}
			return err
		}
		var childCount int64
		if err := tx.Model(&model.Menu{}).Where("parent_id = ?", id).Count(&childCount).Error; err != nil {
			return err
		}
		if childCount > 0 {
			return ErrMenuHasChildren
		}
		if err := tx.Where("menu_id = ?", id).Delete(&model.RoleMenu{}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&menu).Error; err != nil {
			return err
		}
		return auditDeleteTx(tx, model.Menu{}.TableName(), menu.ID, actor.UID, "record", menu.Title)
	})
}
