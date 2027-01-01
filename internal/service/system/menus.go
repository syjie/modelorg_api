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
	// ErrMenuHasEntities 模块仍有实体，不能删除或改成普通菜单分组。
	ErrMenuHasEntities = errors.New("模块下仍有实体，请先移动实体")
	// ErrMenuHierarchy 菜单层级或上级类型不合法。
	ErrMenuHierarchy = errors.New("菜单层级必须符合模块、目录、菜单、按钮的关系，目录可省略")
	// ErrMenuButtonKeyExists 同一菜单下的按钮权限标识重复。
	ErrMenuButtonKeyExists = errors.New("该菜单下已存在相同的按钮权限标识")
	// ErrEntityMenuManaged 实体菜单由实体管理维护归属和显示。
	ErrEntityMenuManaged = errors.New("请在实体管理中配置该实体的导航")
	// ErrMenuOrderChanged 排序提交的同级菜单与当前数据不一致。
	ErrMenuOrderChanged = errors.New("同级菜单已变化，请刷新后重新排序")
	// ErrMenuTargetTypeInvalid 菜单目标类型不合法。
	ErrMenuTargetTypeInvalid = errors.New("菜单目标类型不合法")
	// ErrMenuTargetRequired 菜单目标不能为空。
	ErrMenuTargetRequired = errors.New("菜单目标不能为空")
	// ErrMenuTargetNotAllowed 菜单目标配置与目标类型不匹配。
	ErrMenuTargetNotAllowed = errors.New("菜单目标配置不合法")
	// ErrMenuPageUnknown 内置页面标识不在允许集合内。
	ErrMenuPageUnknown = errors.New("内置页面不存在")
	// ErrMenuTargetUnavailable 菜单目标不存在或不可用。
	ErrMenuTargetUnavailable = errors.New("菜单目标不存在或不可用")
	// ErrEntityMenuModuleRequired 实体菜单必须隶属于一级业务模块。
	ErrEntityMenuModuleRequired = errors.New("实体菜单必须选择所属模块")
	// ErrFixedFlowMenu 流程内置入口只能通过显示开关控制。
	ErrFixedFlowMenu = errors.New("流程是固定模块，请通过显示开关控制")
	// ErrFlowMenuModuleRequired 流程菜单隶属于固定流程模块。
	ErrFlowMenuModuleRequired = errors.New("流程菜单必须位于固定流程模块下")
)

var builtInMenuPagePaths = map[string]string{
	model.MenuPageWorkbench: "/app",
	model.MenuPageFlows:     "/app/flows",
	model.MenuPageTasks:     "/app/tasks",
	model.MenuPageMessages:  "/app/messages",
	model.MenuPageSettings:  "/app/settings",
}

// MenuDTO 菜单返回结构（树形）。
type MenuDTO struct {
	ID            int64     `json:"id"`
	ParentID      int64     `json:"parent_id"`
	Title         string    `json:"title"`
	Path          string    `json:"path"`
	TargetType    string    `json:"target_type"`
	IsEntityGroup bool      `json:"is_entity_group"`
	TargetID      int64     `json:"target_id"`
	TargetKey     string    `json:"target_key"`
	Icon          string    `json:"icon"`
	Sort          int       `json:"sort"`
	Status        int       `json:"status"`
	Children      []MenuDTO `json:"children,omitempty"`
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
		ID:            m.ID,
		ParentID:      m.ParentID,
		Title:         m.Title,
		Path:          m.Path,
		TargetType:    m.TargetType,
		IsEntityGroup: m.IsEntityGroup,
		TargetID:      m.TargetID,
		TargetKey:     m.TargetKey,
		Icon:          m.Icon,
		Sort:          m.Sort,
		Status:        m.Status,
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
	case model.MenuTargetTypeButton:
		if targetID != 0 || len([]rune(targetKey)) > 64 {
			return "", ErrMenuTargetNotAllowed
		}
		if strings.TrimSpace(targetKey) == "" {
			return "", ErrMenuTargetRequired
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
		if err := db.Clauses(clause.Locking{Strength: "SHARE"}).Select("id", "status", "is_system", "owner_entity_id").First(&e, targetID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return "", 0, "", "", ErrMenuTargetUnavailable
			}
			return "", 0, "", "", err
		}
		if e.IsSystem || e.OwnerEntityID != nil || (e.Status != model.EntityStatusPublished && e.Status != model.EntityStatusDraft && e.Status != model.EntityStatusOffline) {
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

// ReorderMenus 在同一事务内保存完整同级菜单顺序，不改变父级或绑定目标。
func ReorderMenus(db *gorm.DB, actor Actor, parentID int64, ids []int64) error {
	if err := requireSuper(actor); err != nil {
		return err
	}
	if parentID < 0 || len(ids) == 0 {
		return ErrMenuOrderChanged
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := lockMenuHierarchy(tx); err != nil {
			return err
		}
		var siblings []model.Menu
		if err := tx.Where("parent_id = ?", parentID).Find(&siblings).Error; err != nil {
			return err
		}
		if len(siblings) != len(ids) {
			return ErrMenuOrderChanged
		}
		byID := make(map[int64]model.Menu, len(siblings))
		for _, menu := range siblings {
			byID[menu.ID] = menu
		}
		for index, id := range ids {
			menu, ok := byID[id]
			if !ok {
				return ErrMenuOrderChanged
			}
			delete(byID, id)
			sortValue := index * 10
			if menu.Sort == sortValue {
				continue
			}
			oldSort := menu.Sort
			if err := tx.Model(&menu).Update("sort", sortValue).Error; err != nil {
				return err
			}
			if err := auditChangesTx(tx, menu.TableName(), id, actor.UID, []fieldChange{{Field: "sort", Old: strconv.Itoa(oldSort), New: strconv.Itoa(sortValue)}}); err != nil {
				return err
			}
		}
		return nil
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
		// 只有完整的启用祖先链才可显示菜单，停用模块会隐藏整棵子树。
		chain := []int64{m.ID}
		cur := m.ParentID
		seen := map[int64]struct{}{m.ID: {}}
		for cur != 0 {
			if _, ok := seen[cur]; ok {
				break
			}
			parent, ok := byID[cur]
			if !ok || parent.Status != statusEnabled {
				break
			}
			seen[cur] = struct{}{}
			chain = append(chain, cur)
			cur = parent.ParentID
		}
		if cur != 0 {
			continue
		}
		for _, id := range chain {
			selected[id] = struct{}{}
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
		case model.MenuTargetTypeButton:
			// 按钮为管理端权限配置节点，不参与应用端导航树。
			continue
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

// syncEntityMenuTitles 使用实体当前名称展示自动生成的导航入口。
func syncEntityMenuTitles(db *gorm.DB, menus []model.Menu) error {
	ids := make([]int64, 0)
	for _, menu := range menus {
		if menu.TargetType == model.MenuTargetTypeEntity {
			ids = append(ids, menu.TargetID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var entities []model.Entity
	if err := db.Select("id", "name").Where("id IN ?", ids).Find(&entities).Error; err != nil {
		return err
	}
	names := make(map[int64]string, len(entities))
	for _, entity := range entities {
		names[entity.ID] = entity.Name
	}
	for i := range menus {
		if menus[i].TargetType == model.MenuTargetTypeEntity {
			if name, ok := names[menus[i].TargetID]; ok {
				menus[i].Title = name
			}
		}
	}
	return nil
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
	if err := syncEntityMenuTitles(db, available); err != nil {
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
	if err := syncEntityMenuTitles(db, all); err != nil {
		return nil, err
	}
	return BuildMenuTree(all), nil
}

// ValidateEntityMenuModule 确保实体所属模块为顶级业务模块。
func ValidateEntityMenuModule(tx *gorm.DB, parentID int64) error {
	if parentID <= 0 {
		return ErrEntityMenuModuleRequired
	}
	if err := lockMenuHierarchy(tx); err != nil {
		return err
	}
	var parent model.Menu
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&parent, parentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrEntityMenuModuleRequired
		}
		return err
	}
	if parent.ParentID != 0 || parent.TargetType != model.MenuTargetTypeGroup || !parent.IsEntityGroup {
		return ErrEntityMenuModuleRequired
	}
	return nil
}

// ValidateEntityMenuParent 确认目录属于指定业务模块，返回实际菜单上级。
func ValidateEntityMenuParent(tx *gorm.DB, moduleID, directoryID int64) (int64, error) {
	if err := ValidateEntityMenuModule(tx, moduleID); err != nil {
		return 0, err
	}
	if directoryID == 0 {
		return moduleID, nil
	}
	var directory model.Menu
	if err := tx.First(&directory, directoryID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, ErrMenuHierarchy
		}
		return 0, err
	}
	if directory.ParentID != moduleID || directory.TargetType != model.MenuTargetTypeGroup {
		return 0, ErrMenuHierarchy
	}
	return directory.ID, nil
}

// lockMenuHierarchy 串行化菜单结构变更，避免添加子菜单与移动分组并发破坏层级。
func lockMenuHierarchy(tx *gorm.DB) error {
	var menus []model.Menu
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Order("id asc").Find(&menus).Error
}

func isFixedFlowModule(menu model.Menu) bool {
	return menu.ParentID == 0 && menu.TargetType == model.MenuTargetTypePage && menu.TargetKey == model.MenuPageFlows
}

func fixedFlowMenuID(menus []model.Menu) (int64, error) {
	for _, menu := range menus {
		if isFixedFlowModule(menu) {
			return menu.ID, nil
		}
	}
	return 0, ErrFlowMenuModuleRequired
}

// validateMenuPlacement 校验修改后的菜单及其子树，确保模块、目录、菜单、按钮关系合法。
func validateMenuPlacement(all []model.Menu, candidate model.Menu) error {
	byID := make(map[int64]model.Menu, len(all)+1)
	children := make(map[int64][]model.Menu)
	for _, menu := range all {
		if menu.ID != candidate.ID {
			byID[menu.ID] = menu
			children[menu.ParentID] = append(children[menu.ParentID], menu)
		}
	}
	byID[candidate.ID] = candidate
	var validate func(model.Menu) error
	validate = func(menu model.Menu) error {
		placement := menu
		if menu.TargetType == model.MenuTargetTypeButton {
			parent, ok := byID[menu.ParentID]
			if !ok || parent.ParentID == 0 || (parent.TargetType != model.MenuTargetTypePage && parent.TargetType != model.MenuTargetTypeEntity && parent.TargetType != model.MenuTargetTypeFlow) {
				return ErrMenuHierarchy
			}
			for _, sibling := range children[menu.ParentID] {
				if sibling.ID != menu.ID && sibling.TargetType == model.MenuTargetTypeButton && sibling.TargetKey == menu.TargetKey {
					return ErrMenuButtonKeyExists
				}
			}
			placement = parent
		}
		root := placement
		if placement.ParentID != 0 {
			parent, ok := byID[placement.ParentID]
			if !ok {
				return ErrMenuParentNotFound
			}
			root = parent
			if parent.ParentID != 0 {
				root, ok = byID[parent.ParentID]
				if !ok || root.ParentID != 0 || parent.TargetType != model.MenuTargetTypeGroup || placement.TargetType == model.MenuTargetTypeGroup {
					return ErrMenuHierarchy
				}
			}
			if root.TargetType != model.MenuTargetTypeGroup && !isFixedFlowModule(root) {
				return ErrMenuHierarchy
			}
		}
		switch placement.TargetType {
		case model.MenuTargetTypeEntity:
			if placement.ParentID == 0 || !root.IsEntityGroup || root.TargetType != model.MenuTargetTypeGroup {
				return ErrEntityMenuModuleRequired
			}
		case model.MenuTargetTypeFlow:
			if placement.ParentID == 0 || !isFixedFlowModule(root) {
				return ErrFlowMenuModuleRequired
			}
		}
		for _, child := range children[menu.ID] {
			if err := validate(child); err != nil {
				return err
			}
		}
		return nil
	}
	// 新建菜单尚无 ID，不能把顶级菜单误当成它的子节点。
	if candidate.ID == 0 {
		delete(children, 0)
	}
	return validate(candidate)
}

// CreateAdminMenu 在菜单管理中新建系统导航，实体入口由实体服务生成。
func CreateAdminMenu(db *gorm.DB, actor Actor, in CreateMenuInput) (MenuDTO, error) {
	if err := requireSuper(actor); err != nil {
		return MenuDTO{}, err
	}
	if strings.EqualFold(strings.TrimSpace(in.TargetType), model.MenuTargetTypeEntity) {
		return MenuDTO{}, ErrEntityMenuManaged
	}
	return CreateMenu(db, actor, in)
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
		if err := lockMenuHierarchy(tx); err != nil {
			return err
		}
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
		if targetType == model.MenuTargetTypePage && targetKey == model.MenuPageFlows {
			return ErrFixedFlowMenu
		}
		if targetType == model.MenuTargetTypeFlow && in.ParentID == 0 {
			in.ParentID, err = fixedFlowMenuID(all)
			if err != nil {
				return err
			}
		}
		menu := model.Menu{
			ParentID:      in.ParentID,
			Title:         in.Title,
			Path:          path,
			TargetType:    targetType,
			IsEntityGroup: targetType == model.MenuTargetTypeGroup && in.ParentID == 0,
			TargetID:      targetID,
			TargetKey:     targetKey,
			Icon:          in.Icon,
			Sort:          in.Sort,
			Status:        status,
		}
		if err := validateMenuPlacement(all, menu); err != nil {
			return err
		}
		if err := tx.Create(&menu).Error; err != nil {
			return err
		}
		// GORM 会在创建时为零值应用模型默认值。
		if status != menu.Status {
			if err := tx.Model(&menu).Update("status", status).Error; err != nil {
				return err
			}
			menu.Status = status
		}
		if err := auditAddTx(tx, model.Menu{}.TableName(), menu.ID, actor.UID, "record", menu.Title); err != nil {
			return err
		}
		if err := auditAddTx(tx, model.Menu{}.TableName(), menu.ID, actor.UID, "parent_id", strconv.FormatInt(menu.ParentID, 10)); err != nil {
			return err
		}
		if err := auditAddTx(tx, model.Menu{}.TableName(), menu.ID, actor.UID, "status", strconv.Itoa(menu.Status)); err != nil {
			return err
		}
		if err := auditAddTx(tx, model.Menu{}.TableName(), menu.ID, actor.UID, "is_entity_group", strconv.FormatBool(menu.IsEntityGroup)); err != nil {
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
	return updateMenu(db, actor, id, in, false)
}

// UpdateAdminMenu 在菜单管理中更新菜单，实体入口只能切换显示状态。
func UpdateAdminMenu(db *gorm.DB, actor Actor, id int64, in UpdateMenuInput) (MenuDTO, error) {
	return updateMenu(db, actor, id, in, true)
}

func updateMenu(db *gorm.DB, actor Actor, id int64, in UpdateMenuInput, admin bool) (MenuDTO, error) {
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
		if in.ParentID != nil || in.TargetType != nil || in.TargetID != nil || in.TargetKey != nil {
			if err := lockMenuHierarchy(tx); err != nil {
				return err
			}
		}
		var menu model.Menu
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&menu, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMenuNotFound
			}
			return err
		}
		if admin {
			if in.TargetType != nil && strings.EqualFold(strings.TrimSpace(*in.TargetType), model.MenuTargetTypeEntity) {
				return ErrEntityMenuManaged
			}
			if menu.TargetType == model.MenuTargetTypeEntity && (in.ParentID != nil || in.Title != nil || in.TargetType != nil || in.TargetID != nil || in.TargetKey != nil || in.Icon != nil || in.Sort != nil) {
				return ErrEntityMenuManaged
			}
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
		} else if effType != menu.TargetType && (effType == model.MenuTargetTypeGroup || effType == model.MenuTargetTypePage || effType == model.MenuTargetTypeButton) {
			effID = 0
		}
		if in.TargetKey != nil {
			effKey = strings.TrimSpace(*in.TargetKey)
		} else if effType != menu.TargetType {
			effKey = ""
		}
		targetChanged := effType != menu.TargetType || effID != menu.TargetID || effKey != menu.TargetKey
		newType, newID, newKey, newPath, err := normalizeMenuTarget(tx, effType, effID, effKey, targetChanged)
		if err != nil {
			return err
		}
		parentID := menu.ParentID
		if in.ParentID != nil {
			parentID = *in.ParentID
		}
		if menu.TargetType == model.MenuTargetTypePage && menu.TargetKey == model.MenuPageFlows {
			if targetChanged || parentID != 0 {
				return ErrFixedFlowMenu
			}
		} else if newType == model.MenuTargetTypePage && newKey == model.MenuPageFlows {
			return ErrFixedFlowMenu
		}
		if newType == model.MenuTargetTypeFlow && parentID == 0 {
			parentID, err = fixedFlowMenuID(all)
			if err != nil {
				return err
			}
			if err := ValidateMenuParent(all, menu.ID, parentID); err != nil {
				return err
			}
		}
		if menu.TargetType == model.MenuTargetTypeGroup && menu.ParentID == 0 && (newType != model.MenuTargetTypeGroup || parentID != 0) {
			var assigned int64
			if err := tx.Model(&model.Entity{}).Where("module_id = ?", menu.ID).Count(&assigned).Error; err != nil {
				return err
			}
			if assigned > 0 {
				return ErrMenuHasEntities
			}

		}
		updates := map[string]any{}
		changes := make([]fieldChange, 0, 10)
		if parentID != menu.ParentID {
			updates["parent_id"] = parentID
			changes = append(changes, fieldChange{
				Field: "parent_id",
				Old:   strconv.FormatInt(menu.ParentID, 10),
				New:   strconv.FormatInt(parentID, 10),
			})
		}
		isEntityGroup := menu.IsEntityGroup
		if newType != model.MenuTargetTypeGroup || parentID != 0 {
			isEntityGroup = false
		} else if menu.TargetType != model.MenuTargetTypeGroup || menu.ParentID != 0 {
			isEntityGroup = true
		}
		if targetChanged || parentID != menu.ParentID {
			candidate := menu
			candidate.ParentID, candidate.TargetType, candidate.TargetKey, candidate.IsEntityGroup = parentID, newType, newKey, isEntityGroup
			if err := validateMenuPlacement(all, candidate); err != nil {
				return err
			}
		}
		if isEntityGroup != menu.IsEntityGroup {
			updates["is_entity_group"] = isEntityGroup
			changes = append(changes, fieldChange{Field: "is_entity_group", Old: strconv.FormatBool(menu.IsEntityGroup), New: strconv.FormatBool(isEntityGroup)})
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
	return deleteMenu(db, actor, id, false)
}

// DeleteAdminMenu 删除系统菜单，实体入口随实体生命周期维护。
func DeleteAdminMenu(db *gorm.DB, actor Actor, id int64) error {
	return deleteMenu(db, actor, id, true)
}

func deleteMenu(db *gorm.DB, actor Actor, id int64, admin bool) error {
	if err := requireSuper(actor); err != nil {
		return err
	}
	if id <= 0 {
		return ErrMenuNotFound
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := lockMenuHierarchy(tx); err != nil {
			return err
		}
		var menu model.Menu
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&menu, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMenuNotFound
			}
			return err
		}
		if admin && menu.TargetType == model.MenuTargetTypeEntity {
			return ErrEntityMenuManaged
		}
		if menu.TargetType == model.MenuTargetTypePage && menu.TargetKey == model.MenuPageFlows {
			return ErrFixedFlowMenu
		}
		if menu.TargetType == model.MenuTargetTypeGroup && menu.ParentID == 0 {
			var assigned int64
			if err := tx.Model(&model.Entity{}).Where("module_id = ?", id).Count(&assigned).Error; err != nil {
				return err
			}
			if assigned > 0 {
				return ErrMenuHasEntities
			}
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
