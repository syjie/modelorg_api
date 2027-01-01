package system

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"modelorg-api/internal/model"
)

func TestBuildMenuTree(t *testing.T) {
	menus := []model.Menu{
		{ID: 2, ParentID: 1, Title: "用户", Path: "/system/users", Sort: 2, Status: 1},
		{ID: 3, ParentID: 1, Title: "角色", Path: "/system/roles", Sort: 1, Status: 1},
		{ID: 1, ParentID: 0, Title: "系统管理", Path: "/system", Sort: 20, Status: 1},
		{ID: 4, ParentID: 0, Title: "流程", Path: "/flows", Sort: 10, Status: 1},
	}

	tree := BuildMenuTree(menus)
	if len(tree) != 2 {
		t.Fatalf("root count = %d, want 2", len(tree))
	}
	if tree[0].ID != 4 || tree[1].ID != 1 {
		t.Fatalf("root order = [%d %d], want [4 1]", tree[0].ID, tree[1].ID)
	}
	children := tree[1].Children
	if len(children) != 2 {
		t.Fatalf("system children = %d, want 2", len(children))
	}
	if children[0].ID != 3 || children[1].ID != 2 {
		t.Fatalf("children order = [%d %d], want [3 2]", children[0].ID, children[1].ID)
	}
	if children[0].Path != "/system/roles" || children[0].ParentID != 1 {
		t.Fatalf("child dto = %#v", children[0])
	}
	if len(tree[0].Children) != 0 {
		t.Fatalf("leaf children = %#v, want empty", tree[0].Children)
	}

	empty := BuildMenuTree(nil)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty tree = %#v, want non-nil empty slice", empty)
	}
}

func TestBuildMenuTreeOrphanBecomesRoot(t *testing.T) {
	tree := BuildMenuTree([]model.Menu{
		{ID: 2, ParentID: 99, Title: "孤儿", Sort: 1, Status: 1},
	})
	if len(tree) != 1 || tree[0].ID != 2 {
		t.Fatalf("orphan tree = %#v, want root menu 2", tree)
	}
}

func TestFilterAuthorizedMenus(t *testing.T) {
	all := []model.Menu{
		{ID: 1, ParentID: 0, Title: "系统管理", Sort: 1, Status: 1},
		{ID: 2, ParentID: 1, Title: "用户", Sort: 2, Status: 1},
		{ID: 3, ParentID: 2, Title: "用户详情", Sort: 3, Status: 1},
		{ID: 4, ParentID: 0, Title: "停用目录", Sort: 4, Status: 0},
		{ID: 5, ParentID: 4, Title: "停用目录下的启用菜单", Sort: 5, Status: 1},
		{ID: 6, ParentID: 0, Title: "流程", Sort: 6, Status: 1},
	}

	got := FilterAuthorizedMenus(all, []int64{3, 4, 999})
	if len(got) != 3 {
		t.Fatalf("filtered count = %d, want 3: %#v", len(got), got)
	}
	wantIDs := []int64{1, 2, 3}
	for i, want := range wantIDs {
		if got[i].ID != want {
			t.Fatalf("filtered[%d] = %d, want %d", i, got[i].ID, want)
		}
	}

	// 停用父级下的启用子菜单也不可见。
	closure := FilterAuthorizedMenus(all, []int64{5})
	if len(closure) != 0 {
		t.Fatalf("disabled parent closure = %#v, want empty", closure)
	}

	// 仅授权停用菜单不得返回。
	disabled := FilterAuthorizedMenus(all, []int64{4})
	if len(disabled) != 0 {
		t.Fatalf("disabled granted menu returned: %#v", disabled)
	}

	none := FilterAuthorizedMenus(all, nil)
	if none == nil || len(none) != 0 {
		t.Fatalf("no grant = %#v, want non-nil empty slice", none)
	}
}

func TestPruneEmptyMenuGroups(t *testing.T) {
	tree := []MenuDTO{
		{
			ID: 1, Title: "空分组", TargetType: model.MenuTargetTypeGroup,
			Children: []MenuDTO{{ID: 2, Title: "空子分组", TargetType: model.MenuTargetTypeGroup}},
		},
		{
			ID: 3, Title: "保留分组", TargetType: model.MenuTargetTypeGroup,
			Children: []MenuDTO{{ID: 4, Title: "工作台", Path: "/app", TargetType: model.MenuTargetTypePage}},
		},
	}
	got := pruneEmptyMenuGroups(tree)
	if len(got) != 1 || got[0].ID != 3 || len(got[0].Children) != 1 {
		t.Fatalf("pruned tree = %#v, want group 3 with page 4", got)
	}
}

func TestValidateMenuParent(t *testing.T) {
	menus := []model.Menu{
		{ID: 1, ParentID: 0},
		{ID: 2, ParentID: 1},
		{ID: 3, ParentID: 2},
		{ID: 4, ParentID: 0},
	}
	tests := []struct {
		name     string
		menuID   int64
		parentID int64
		wantErr  error
	}{
		{name: "root parent", menuID: 2, parentID: 0},
		{name: "ancestor as parent", menuID: 2, parentID: 1},
		{name: "self", menuID: 1, parentID: 1, wantErr: ErrMenuParentCycle},
		{name: "direct child", menuID: 1, parentID: 2, wantErr: ErrMenuParentCycle},
		{name: "grandchild", menuID: 1, parentID: 3, wantErr: ErrMenuParentCycle},
		{name: "valid sibling", menuID: 2, parentID: 4},
		{name: "missing parent", menuID: 2, parentID: 99, wantErr: ErrMenuParentNotFound},
		{name: "create under existing", menuID: 0, parentID: 3},
		{name: "create under missing", menuID: 0, parentID: 99, wantErr: ErrMenuParentNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateMenuParent(menus, tt.menuID, tt.parentID)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ValidateMenuParent(%d, %d) error = %v, want %v", tt.menuID, tt.parentID, err, tt.wantErr)
			}
		})
	}

	cyclic := []model.Menu{
		{ID: 1, ParentID: 2},
		{ID: 2, ParentID: 1},
	}
	if err := ValidateMenuParent(cyclic, 0, 1); !errors.Is(err, ErrMenuParentCycle) {
		t.Fatalf("existing cycle error = %v, want ErrMenuParentCycle", err)
	}
}

func TestDeriveMenuPath(t *testing.T) {
	tests := []struct {
		name       string
		targetType string
		targetID   int64
		targetKey  string
		wantPath   string
		wantErr    error
	}{
		{name: "group", targetType: model.MenuTargetTypeGroup, wantPath: ""},
		{name: "workbench page", targetType: model.MenuTargetTypePage, targetKey: model.MenuPageWorkbench, wantPath: "/app"},
		{name: "fixed flows page", targetType: model.MenuTargetTypePage, targetKey: model.MenuPageFlows, wantPath: "/app/flows"},
		{name: "tasks page", targetType: model.MenuTargetTypePage, targetKey: model.MenuPageTasks, wantPath: "/app/tasks"},
		{name: "messages page", targetType: model.MenuTargetTypePage, targetKey: model.MenuPageMessages, wantPath: "/app/messages"},
		{name: "settings page", targetType: model.MenuTargetTypePage, targetKey: model.MenuPageSettings, wantPath: "/app/settings"},
		{name: "entity", targetType: model.MenuTargetTypeEntity, targetID: 12, wantPath: "/app/entities/12"},
		{name: "flow", targetType: model.MenuTargetTypeFlow, targetID: 34, wantPath: "/app/flows/34/start"},
		{name: "button", targetType: model.MenuTargetTypeButton, targetKey: "create", wantPath: ""},
		{name: "button without key", targetType: model.MenuTargetTypeButton, wantErr: ErrMenuTargetRequired},
		{name: "button with target id", targetType: model.MenuTargetTypeButton, targetID: 1, targetKey: "create", wantErr: ErrMenuTargetNotAllowed},
		{name: "group with target", targetType: model.MenuTargetTypeGroup, targetID: 1, wantErr: ErrMenuTargetNotAllowed},
		{name: "unknown page", targetType: model.MenuTargetTypePage, targetKey: "unknown", wantErr: ErrMenuPageUnknown},
		{name: "page with id", targetType: model.MenuTargetTypePage, targetID: 1, targetKey: model.MenuPageTasks, wantErr: ErrMenuTargetNotAllowed},
		{name: "entity without id", targetType: model.MenuTargetTypeEntity, wantErr: ErrMenuTargetRequired},
		{name: "entity with key", targetType: model.MenuTargetTypeEntity, targetID: 1, targetKey: "x", wantErr: ErrMenuTargetNotAllowed},
		{name: "flow without id", targetType: model.MenuTargetTypeFlow, wantErr: ErrMenuTargetRequired},
		{name: "unknown type", targetType: "bad", wantErr: ErrMenuTargetTypeInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := DeriveMenuPath(tt.targetType, tt.targetID, tt.targetKey)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("DeriveMenuPath error = %v, want %v", err, tt.wantErr)
			}
			if got != tt.wantPath {
				t.Fatalf("DeriveMenuPath path = %q, want %q", got, tt.wantPath)
			}
		})
	}
}

func TestFourLevelMenuPlacement(t *testing.T) {
	module := model.Menu{ID: 1, TargetType: model.MenuTargetTypeGroup, IsEntityGroup: true}
	directory := model.Menu{ID: 2, ParentID: 1, TargetType: model.MenuTargetTypeGroup}
	menu := model.Menu{ID: 3, ParentID: 2, TargetType: model.MenuTargetTypeEntity, TargetID: 10}
	button := model.Menu{ID: 4, ParentID: 3, TargetType: model.MenuTargetTypeButton, TargetKey: "create"}
	all := []model.Menu{module, directory, menu, button}
	for _, candidate := range all {
		if err := validateMenuPlacement(all, candidate); err != nil {
			t.Fatalf("valid placement %d: %v", candidate.ID, err)
		}
	}
	menu.ParentID = module.ID
	if err := validateMenuPlacement(all, menu); err != nil {
		t.Fatalf("menu without directory: %v", err)
	}
	for _, parentID := range []int64{0, module.ID, directory.ID, button.ID} {
		candidate := model.Menu{ParentID: parentID, TargetType: model.MenuTargetTypeButton, TargetKey: "edit"}
		if err := validateMenuPlacement(all, candidate); !errors.Is(err, ErrMenuHierarchy) {
			t.Fatalf("button parent %d: %v", parentID, err)
		}
	}
	duplicate := model.Menu{ParentID: menu.ID, TargetType: model.MenuTargetTypeButton, TargetKey: button.TargetKey}
	if err := validateMenuPlacement(all, duplicate); !errors.Is(err, ErrMenuButtonKeyExists) {
		t.Fatalf("duplicate button key: %v", err)
	}
	menu.TargetType = model.MenuTargetTypeGroup
	if err := validateMenuPlacement(all, menu); !errors.Is(err, ErrMenuHierarchy) {
		t.Fatalf("directory with button child: %v", err)
	}
}

func TestFilterAvailableMenuTargets(t *testing.T) {
	menus := []model.Menu{
		{ID: 1, ParentID: 0, Title: "工作台", TargetType: model.MenuTargetTypePage, TargetKey: model.MenuPageWorkbench, Path: "/app", Status: 1},
		{ID: 2, ParentID: 0, Title: "业务", TargetType: model.MenuTargetTypeGroup, Status: 1},
		{ID: 3, ParentID: 2, Title: "可用实体", TargetType: model.MenuTargetTypeEntity, TargetID: 11, Path: "/app/entities/11", Status: 1},
		{ID: 4, ParentID: 2, Title: "下架实体", TargetType: model.MenuTargetTypeEntity, TargetID: 12, Path: "/app/entities/12", Status: 1},
		{ID: 5, ParentID: 2, Title: "可用流程", TargetType: model.MenuTargetTypeFlow, TargetID: 21, Path: "/app/flows/21/start", Status: 1},
		{ID: 6, ParentID: 2, Title: "下架流程", TargetType: model.MenuTargetTypeFlow, TargetID: 22, Path: "/app/flows/22/start", Status: 1},
		{ID: 7, ParentID: 3, Title: "新增", TargetType: model.MenuTargetTypeButton, TargetKey: "create", Status: 1},
	}
	got := FilterAvailableMenuTargets(menus,
		map[int64]struct{}{11: {}},
		map[int64]struct{}{21: {}},
	)
	wantIDs := []int64{1, 2, 3, 5}
	if len(got) != len(wantIDs) {
		t.Fatalf("filtered menus = %#v, want ids %v", got, wantIDs)
	}
	for i, want := range wantIDs {
		if got[i].ID != want {
			t.Fatalf("filtered[%d].ID = %d, want %d", i, got[i].ID, want)
		}
	}

	tree := BuildMenuTree(got)
	if len(tree) != 2 || len(tree[1].Children) != 2 {
		t.Fatalf("tree = %#v, want group with 2 available leaves", tree)
	}
}

func TestValidateDeptParent(t *testing.T) {
	depts := []model.Dept{
		{ID: 1},
		{ID: 2, ParentID: 1},
		{ID: 3, ParentID: 2},
	}
	if err := ValidateDeptParent(depts, 1, 1); !errors.Is(err, ErrDeptParentCycle) {
		t.Fatalf("self parent error = %v, want ErrDeptParentCycle", err)
	}
	if err := ValidateDeptParent(depts, 1, 3); !errors.Is(err, ErrDeptParentCycle) {
		t.Fatalf("descendant parent error = %v, want ErrDeptParentCycle", err)
	}
	if err := ValidateDeptParent(depts, 3, 0); err != nil {
		t.Fatalf("root parent error = %v", err)
	}
	if err := ValidateDeptParent(depts, 0, 99); !errors.Is(err, ErrDeptParentNotFound) {
		t.Fatalf("missing parent error = %v, want ErrDeptParentNotFound", err)
	}
}

func TestValidateStatus(t *testing.T) {
	for _, status := range []int{statusDisabled, statusEnabled} {
		if err := ValidateStatus(status); err != nil {
			t.Fatalf("ValidateStatus(%d) error = %v", status, err)
		}
	}
	for _, status := range []int{-1, 2, 99} {
		if err := ValidateStatus(status); !errors.Is(err, ErrInvalidStatus) {
			t.Fatalf("ValidateStatus(%d) error = %v, want ErrInvalidStatus", status, err)
		}
	}
}

func TestValidatePassword(t *testing.T) {
	if err := validatePassword("123456"); err != nil {
		t.Fatalf("6 chars error = %v", err)
	}
	if err := validatePassword("密码密码密码"); err != nil {
		t.Fatalf("6 runes error = %v", err)
	}
	if err := validatePassword("12345"); !errors.Is(err, ErrPasswordTooShort) {
		t.Fatalf("5 chars error = %v, want ErrPasswordTooShort", err)
	}
	if err := validatePassword(strings.Repeat("a", 73)); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatalf("73 bytes error = %v, want ErrPasswordTooLong", err)
	}
}

func TestNormalizeCreateUserInput(t *testing.T) {
	in := CreateUserInput{
		Username: "  admin  ",
		Nickname: "  管理员  ",
		Password: "123456",
		RoleIDs:  []int64{3, 1, 3},
	}
	got, err := normalizeCreateUserInput(in)
	if err != nil {
		t.Fatalf("normalizeCreateUserInput() error = %v", err)
	}
	if got.Username != "admin" || got.Nickname != "管理员" {
		t.Fatalf("trimmed = %#v", got)
	}
	if got.Status == nil || *got.Status != statusEnabled {
		t.Fatalf("default status = %v, want 1", got.Status)
	}
	if len(got.RoleIDs) != 2 || got.RoleIDs[0] != 1 || got.RoleIDs[1] != 3 {
		t.Fatalf("role ids = %v, want [1 3]", got.RoleIDs)
	}

	tests := []struct {
		name    string
		in      CreateUserInput
		wantErr error
	}{
		{name: "blank username", in: CreateUserInput{Username: " ", Nickname: "n", Password: "123456"}, wantErr: ErrUsernameRequired},
		{name: "blank nickname", in: CreateUserInput{Username: "u", Nickname: " ", Password: "123456"}, wantErr: ErrNicknameRequired},
		{name: "short password", in: CreateUserInput{Username: "u", Nickname: "n", Password: "12345"}, wantErr: ErrPasswordTooShort},
		{name: "negative dept", in: CreateUserInput{Username: "u", Nickname: "n", Password: "123456", DeptID: -1}, wantErr: ErrInvalidDeptID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := normalizeCreateUserInput(tt.in); !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
		})
	}

	badStatus := 2
	if _, err := normalizeCreateUserInput(CreateUserInput{
		Username: "u", Nickname: "n", Password: "123456", Status: &badStatus,
	}); !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("bad status error = %v, want ErrInvalidStatus", err)
	}
}

func TestValidateDisableUser(t *testing.T) {
	normal := model.User{ID: 10, Status: statusEnabled}
	if err := validateDisableUser(99, normal, nil); err != nil {
		t.Fatalf("disable normal user error = %v", err)
	}
	if err := validateDisableUser(10, normal, nil); !errors.Is(err, ErrCannotDisableSelf) {
		t.Fatalf("disable self error = %v, want ErrCannotDisableSelf", err)
	}

	super := model.User{ID: 1, Status: statusEnabled, IsSuper: true}
	if err := validateDisableUser(2, super, []int64{1}); !errors.Is(err, ErrLastSuperAdmin) {
		t.Fatalf("disable last super error = %v, want ErrLastSuperAdmin", err)
	}
	if err := validateDisableUser(2, super, []int64{1, 2}); err != nil {
		t.Fatalf("disable one of two supers error = %v", err)
	}
	if err := validateDisableUser(1, super, []int64{1, 2}); !errors.Is(err, ErrCannotDisableSelf) {
		t.Fatalf("disable self super error = %v, want ErrCannotDisableSelf", err)
	}
	disabledSuper := model.User{ID: 1, Status: statusDisabled, IsSuper: true}
	if err := validateDisableUser(2, disabledSuper, nil); err != nil {
		t.Fatalf("disable already disabled super error = %v", err)
	}
}

func TestIDListHelpers(t *testing.T) {
	got := normalizeIDs([]int64{3, 1, 3, 2})
	if len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("normalizeIDs = %v, want [1 2 3]", got)
	}
	if formatIDs(nil) != "[]" {
		t.Fatalf("formatIDs(nil) = %q, want []", formatIDs(nil))
	}
	if formatIDs([]int64{2, 1, 2}) != "[1,2]" {
		t.Fatalf("formatIDs = %q, want [1,2]", formatIDs([]int64{2, 1, 2}))
	}
	if !sameIDs([]int64{2, 1}, []int64{1, 2}) {
		t.Fatal("sameIDs should ignore order and duplicates")
	}
	if sameIDs([]int64{1}, []int64{1, 2}) {
		t.Fatal("sameIDs should detect different lengths")
	}
}

func TestUserDTOJSONOmitsPassword(t *testing.T) {
	dto := userToDTO(model.User{
		ID:           1,
		Username:     "admin",
		Nickname:     "管理员",
		PasswordHash: "secret-hash",
		Status:       statusEnabled,
		IsSuper:      true,
	}, nil)
	if dto.RoleIDs == nil || len(dto.RoleIDs) != 0 {
		t.Fatalf("role ids = %#v, want non-nil empty slice", dto.RoleIDs)
	}
	raw, err := json.Marshal(dto)
	if err != nil {
		t.Fatalf("marshal error = %v", err)
	}
	if strings.Contains(string(raw), "password") || strings.Contains(string(raw), "secret-hash") {
		t.Fatalf("user dto leaked password: %s", raw)
	}
}
