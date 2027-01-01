package entity

import (
	"errors"
	"strings"
	"testing"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/system"

	"gorm.io/gorm"
)

func TestEntityModuleMenuLifecycle(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	actor := system.Actor{UID: 1, IsSuper: true}
	if err := transaction(func(tx *gorm.DB) error {
		module, err := system.CreateMenu(tx, actor, system.CreateMenuInput{Title: "CRM", TargetType: model.MenuTargetTypeGroup})
		if err != nil {
			return err
		}
		customer, err := CreateEntity(tx, actor.UID, CreateInput{Name: "客户", APIName: "crm_customers", ModuleID: module.ID})
		if err != nil {
			return err
		}
		var menu model.Menu
		if err := tx.Where("target_type = ? AND target_id = ?", model.MenuTargetTypeEntity, customer.ID).First(&menu).Error; err != nil {
			return err
		}
		if menu.ParentID != module.ID || menu.Title != customer.Name {
			t.Fatalf("incorrect entity menu: %+v", menu)
		}
		checkVisible := func(want bool) error {
			tree, err := system.ListMenuTree(tx, actor)
			if err != nil {
				return err
			}
			for _, root := range tree {
				if root.ID == module.ID {
					if !want || len(root.Children) != 1 || root.Children[0].ID != menu.ID {
						t.Fatalf("unexpected module: %+v", root)
					}
					return nil
				}
			}
			if want {
				t.Fatal("published entity module is missing")
			}
			return nil
		}
		if err := checkVisible(false); err != nil {
			return err
		}
		if err := tx.Model(customer).Update("status", model.EntityStatusPublished).Error; err != nil {
			return err
		}
		if err := checkVisible(true); err != nil {
			return err
		}
		hidden := 0
		if _, err := system.UpdateMenu(tx, actor, module.ID, system.UpdateMenuInput{Status: &hidden}); err != nil {
			return err
		}
		if err := checkVisible(false); err != nil {
			return err
		}
		if _, err := CreateEntity(tx, actor.UID, CreateInput{Name: "错误模块", APIName: "invalid_module", ModuleID: menu.ID}); !errors.Is(err, system.ErrEntityMenuModuleRequired) {
			t.Fatalf("invalid module error = %v", err)
		}
		var count int64
		if err := tx.Model(&model.Entity{}).Where("api_name = ?", "invalid_module").Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			t.Fatal("failed creation left an entity")
		}
		draft, err := CreateEntity(tx, actor.UID, CreateInput{Name: "联系人", APIName: "crm_contacts", ModuleID: module.ID})
		if err != nil {
			return err
		}
		var draftMenu model.Menu
		if err := tx.Where("target_type = ? AND target_id = ?", model.MenuTargetTypeEntity, draft.ID).First(&draftMenu).Error; err != nil {
			return err
		}
		button, err := system.CreateMenu(tx, actor, system.CreateMenuInput{ParentID: draftMenu.ID, Title: "新增", TargetType: model.MenuTargetTypeButton, TargetKey: "create"})
		if err != nil {
			return err
		}
		if err := tx.Create(&model.RoleMenu{RoleID: 1, MenuID: button.ID}).Error; err != nil {
			return err
		}
		if err := DeleteInitialDesign(tx, actor.UID, draft.ID, 0); err != nil {
			return err
		}
		if err := tx.Model(&model.Menu{}).Where("target_type = ? AND target_id = ?", model.MenuTargetTypeEntity, draft.ID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			t.Fatal("deleted draft left a menu")
		}
		if err := tx.Model(&model.Menu{}).Where("id = ?", button.ID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			t.Fatal("deleted draft left a button")
		}
		if err := tx.Model(&model.RoleMenu{}).Where("menu_id = ?", button.ID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			t.Fatal("deleted draft left a button grant")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestEntityDirectoryAndSharedMenuSort(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	actor := system.Actor{UID: 1, IsSuper: true}
	if err := transaction(func(tx *gorm.DB) error {
		module, err := system.CreateAdminMenu(tx, actor, system.CreateMenuInput{Title: "工程管理", TargetType: model.MenuTargetTypeGroup})
		if err != nil {
			return err
		}
		directory, err := system.CreateAdminMenu(tx, actor, system.CreateMenuInput{Title: "项目目录", ParentID: module.ID, TargetType: model.MenuTargetTypeGroup})
		if err != nil {
			return err
		}
		first, err := CreateEntity(tx, actor.UID, CreateInput{Name: "项目管理", APIName: "project_main", ModuleID: module.ID, DirectoryID: directory.ID})
		if err != nil {
			return err
		}
		hidden := false
		second, err := CreateEntity(tx, actor.UID, CreateInput{Name: "子项目", APIName: "project_sub", ModuleID: module.ID, DirectoryID: directory.ID, MenuVisible: &hidden})
		if err != nil {
			return err
		}
		list, err := ListEntitiesByModule(tx, 1, 20, "", -1, actor.UID, nil, true, &module.ID)
		if err != nil {
			return err
		}
		if len(list.List) != 2 || list.List[0].DirectoryID != directory.ID || list.List[1].DirectoryID != directory.ID || list.List[1].MenuVisible {
			t.Fatalf("entity directory list = %+v", list.List)
		}
		direct, err := CreateEntity(tx, actor.UID, CreateInput{Name: "模块直属实体", APIName: "project_direct", ModuleID: module.ID})
		if err != nil {
			return err
		}
		unassigned, err := CreateEntity(tx, actor.UID, CreateInput{Name: "未归属客户", APIName: "unassigned_customer"})
		if err != nil {
			return err
		}
		catalog, err := ListEntityNavigation(tx)
		if err != nil {
			return err
		}
		byID := make(map[int64]NavigationItem, len(catalog))
		for _, item := range catalog {
			byID[item.ID] = item
		}
		if len(catalog) != 4 || byID[first.ID].DirectoryID != directory.ID || byID[second.ID].MenuID == 0 || byID[direct.ID].ModuleID != module.ID || byID[direct.ID].DirectoryID != 0 || byID[unassigned.ID].Name != unassigned.Name || byID[unassigned.ID].ModuleID != 0 || byID[unassigned.ID].MenuID != 0 {
			t.Fatalf("entity navigation catalog = %+v", catalog)
		}
		selected, err := ListEntitiesByNavigation(tx, 1, 20, "", -1, nil, true, &module.ID, &directory.ID, &second.ID)
		if err != nil {
			return err
		}
		if selected.Total != 1 || len(selected.List) != 1 || selected.List[0].ID != second.ID {
			t.Fatalf("selected entity = %+v", selected)
		}
		filtered, err := ListEntitiesByDirectory(tx, 2, 1, "", -1, actor.UID, nil, true, &module.ID, &directory.ID)
		if err != nil {
			return err
		}
		if filtered.Total != 2 || len(filtered.List) != 1 || filtered.List[0].ID != second.ID || filtered.List[0].MenuVisible {
			t.Fatalf("directory filter pagination = %+v", filtered)
		}
		firstMenu, secondMenu := list.List[0].MenuID, list.List[1].MenuID
		if err := system.ReorderMenus(tx, actor, directory.ID, []int64{secondMenu, firstMenu}); err != nil {
			return err
		}
		list, err = ListEntitiesByModule(tx, 1, 1, "", -1, actor.UID, nil, true, &module.ID)
		if err != nil {
			return err
		}
		if len(list.List) != 1 || list.List[0].ID != second.ID {
			t.Fatalf("entity order = %+v", list.List)
		}
		if err := system.ReorderMenus(tx, actor, directory.ID, []int64{secondMenu, module.ID}); !errors.Is(err, system.ErrMenuOrderChanged) {
			t.Fatalf("cross-level reorder = %v", err)
		}
		tree, err := system.ListAllMenuTree(tx, actor)
		if err != nil {
			return err
		}
		for _, root := range tree {
			if root.ID == module.ID && (root.Children[0].Children[0].ID != secondMenu || root.Children[0].Children[1].ID != firstMenu) {
				t.Fatalf("menu order = %+v", root.Children)
			}
		}
		if _, err := system.CreateAdminMenu(tx, actor, system.CreateMenuInput{Title: "重复项目", ParentID: directory.ID, TargetType: model.MenuTargetTypeEntity, TargetID: first.ID}); !errors.Is(err, system.ErrEntityMenuManaged) {
			t.Fatalf("manual entity menu = %v", err)
		}
		show := true
		if err := UpdateEntityNavigation(tx, actor.UID, second.ID, NavigationInput{MenuVisible: &show}); err != nil {
			return err
		}
		var menu model.Menu
		if err := tx.First(&menu, secondMenu).Error; err != nil {
			return err
		}
		if menu.Status != 1 || menu.ParentID != directory.ID || menu.Sort != 0 {
			t.Fatalf("visibility changed placement or sort = %+v", menu)
		}
		if err := UpdateEntityNavigation(tx, actor.UID, first.ID, NavigationInput{DirectoryID: &module.ID}); !errors.Is(err, system.ErrMenuHierarchy) {
			t.Fatalf("invalid directory = %v", err)
		}
		if err := tx.Create(&model.RoleMenu{RoleID: 1, MenuID: firstMenu}).Error; err != nil {
			return err
		}
		noDirectory := int64(0)
		if err := UpdateEntityNavigation(tx, actor.UID, first.ID, NavigationInput{DirectoryID: &noDirectory}); err != nil {
			return err
		}
		menu = model.Menu{}
		if err := tx.First(&menu, firstMenu).Error; err != nil {
			return err
		}
		if menu.ParentID != module.ID {
			t.Fatalf("entity menu was not moved: %+v", menu)
		}
		var grant model.RoleMenu
		if err := tx.Where("menu_id = ?", firstMenu).First(&grant).Error; err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestEntityGroupingSurvivesMenuVisibilityAndDeletion(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	actor := system.Actor{UID: 1, IsSuper: true}
	if err := transaction(func(tx *gorm.DB) error {
		crm, err := system.CreateMenu(tx, actor, system.CreateMenuInput{Title: "CRM", TargetType: model.MenuTargetTypeGroup})
		if err != nil {
			return err
		}
		erp, err := system.CreateMenu(tx, actor, system.CreateMenuInput{Title: "ERP", TargetType: model.MenuTargetTypeGroup})
		if err != nil {
			return err
		}
		hidden := false
		customer, err := CreateEntity(tx, actor.UID, CreateInput{Name: "客户", APIName: "group_customer", ModuleID: crm.ID, MenuVisible: &hidden})
		if err != nil {
			return err
		}
		check := func(group int64, visible bool) error {
			list, err := ListEntitiesByModule(tx, 1, 20, "", -1, actor.UID, nil, true, &group)
			if err != nil {
				return err
			}
			if len(list.List) != 1 || list.List[0].ID != customer.ID || list.List[0].ModuleID != group || list.List[0].MenuVisible != visible {
				t.Fatalf("group list = %+v", list)
			}
			return nil
		}
		if err := check(crm.ID, false); err != nil {
			return err
		}
		var menu model.Menu
		if err := tx.Where("target_type = ? AND target_id = ?", model.MenuTargetTypeEntity, customer.ID).First(&menu).Error; err != nil {
			return err
		}
		if menu.Status != 0 {
			t.Fatalf("hidden menu status = %d", menu.Status)
		}
		grant := model.RoleMenu{RoleID: 1, MenuID: menu.ID}
		if err := tx.Create(&grant).Error; err != nil {
			return err
		}
		group, err := system.CreateMenu(tx, actor, system.CreateMenuInput{ParentID: crm.ID, Title: "客户管理", TargetType: model.MenuTargetTypeGroup})
		if err != nil {
			return err
		}
		if _, err := system.UpdateMenu(tx, actor, menu.ID, system.UpdateMenuInput{ParentID: &group.ID}); err != nil {
			return err
		}
		shown := true
		if err := UpdateEntityNavigation(tx, actor.UID, customer.ID, NavigationInput{MenuVisible: &shown}); err != nil {
			return err
		}
		if err := check(crm.ID, true); err != nil {
			return err
		}
		if err := tx.First(&menu, menu.ID).Error; err != nil {
			return err
		}
		if menu.ParentID != group.ID {
			t.Fatalf("visibility update changed the second-level menu parent: %+v", menu)
		}
		if _, err := system.CreateMenu(tx, actor, system.CreateMenuInput{ParentID: menu.ID, Title: "无效三级菜单", TargetType: model.MenuTargetTypeGroup}); !errors.Is(err, system.ErrMenuHierarchy) {
			t.Fatalf("invalid third level: %v", err)
		}
		destination, err := system.CreateMenu(tx, actor, system.CreateMenuInput{ParentID: erp.ID, Title: "销售目录", TargetType: model.MenuTargetTypeGroup})
		if err != nil {
			return err
		}
		menuID := menu.ID
		if err := UpdateEntityNavigation(tx, actor.UID, customer.ID, NavigationInput{ModuleID: &erp.ID, DirectoryID: &destination.ID}); err != nil {
			return err
		}
		if err := check(erp.ID, true); err != nil {
			return err
		}
		catalog, err := ListEntityNavigation(tx)
		if err != nil {
			return err
		}
		if len(catalog) != 1 || catalog[0].ModuleID != erp.ID || catalog[0].DirectoryID != destination.ID || catalog[0].MenuID != menuID {
			t.Fatalf("cross-module directory move = %+v", catalog)
		}
		if err := tx.First(&grant, grant.ID).Error; err != nil {
			return err
		}
		if grant.MenuID != menuID {
			t.Fatalf("moving to a different directory changed role grant: %+v", grant)
		}
		noDirectory := int64(0)
		if err := UpdateEntityNavigation(tx, actor.UID, customer.ID, NavigationInput{ModuleID: &erp.ID, DirectoryID: &noDirectory, MenuVisible: &hidden}); err != nil {
			return err
		}
		if err := check(erp.ID, false); err != nil {
			return err
		}
		if err := tx.First(&menu, menu.ID).Error; err != nil {
			return err
		}
		if menu.ParentID != erp.ID || menu.Status != 0 {
			t.Fatalf("moved menu = %+v", menu)
		}
		if err := tx.First(&grant, grant.ID).Error; err != nil {
			return err
		}
		if err := system.DeleteMenu(tx, actor, menu.ID); err != nil {
			return err
		}
		if err := check(erp.ID, false); err != nil {
			return err
		}
		if err := system.DeleteMenu(tx, actor, erp.ID); !errors.Is(err, system.ErrMenuHasEntities) {
			t.Fatalf("delete occupied group: %v", err)
		}
		if err := UpdateEntityNavigation(tx, actor.UID, customer.ID, NavigationInput{MenuVisible: &shown}); err != nil {
			return err
		}
		return check(erp.ID, true)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestShowMenuForPreviouslyUngroupedEntity(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	actor := system.Actor{UID: 1, IsSuper: true}
	if err := transaction(func(tx *gorm.DB) error {
		module, err := system.CreateMenu(tx, actor, system.CreateMenuInput{Title: "项目管理", TargetType: model.MenuTargetTypeGroup})
		if err != nil {
			return err
		}
		child, err := CreateEntity(tx, actor.UID, CreateInput{Name: "子项目管理", APIName: "ungrouped_subproject"})
		if err != nil {
			return err
		}
		if err := tx.Model(child).Update("status", model.EntityStatusPublished).Error; err != nil {
			return err
		}
		show := true
		if err := UpdateEntityNavigation(tx, actor.UID, child.ID, NavigationInput{ModuleID: &module.ID, MenuVisible: &show}); err != nil {
			return err
		}
		list, err := ListEntitiesByModule(tx, 1, 20, "", -1, actor.UID, nil, true, &module.ID)
		if err != nil {
			return err
		}
		if len(list.List) != 1 || list.List[0].ID != child.ID || !list.List[0].MenuVisible {
			t.Fatalf("entity menu visibility = %+v", list)
		}
		tree, err := system.ListMenuTree(tx, actor)
		if err != nil {
			return err
		}
		for _, root := range tree {
			if root.ID == module.ID && len(root.Children) == 1 && root.Children[0].TargetID == child.ID {
				return nil
			}
		}
		t.Fatal("enabled entity is missing from the application menu")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestGroupedEntityImportAndCopy(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	actor := system.Actor{UID: 1, IsSuper: true}
	if err := transaction(func(tx *gorm.DB) error {
		module, err := system.CreateMenu(tx, actor, system.CreateMenuInput{Title: "CRM", TargetType: model.MenuTargetTypeGroup})
		if err != nil {
			return err
		}
		csv := strings.Join([]string{
			",对象,导入客户", ",API 名称,group_import_customer", ",,,",
			"No,字段名称,字段ApiName,字段类型,是否必填,选项值,关联对象ApiName,字段提示信息",
			"1,说明,description,单行文本,否,,,",
		}, "\n")
		imported, err := ImportDefinitionInModule(tx, actor.UID, "customer.csv", strings.NewReader(csv), nil, module.ID)
		if err != nil {
			return err
		}
		copied, err := CopySavedDesign(tx, imported.EntityID, actor.UID, true, "导入客户副本", "group_import_customer_copy")
		if err != nil {
			return err
		}
		list, err := ListEntitiesByModule(tx, 1, 20, "", -1, actor.UID, nil, true, &module.ID)
		if err != nil {
			return err
		}
		if len(list.List) != 2 || list.List[0].ID != imported.EntityID || !list.List[0].MenuVisible || list.List[1].ID != copied.ID || list.List[1].MenuVisible {
			t.Fatalf("imported and copied module entities = %+v", list)
		}
		directory, err := system.CreateMenu(tx, actor, system.CreateMenuInput{Title: "客户目录", ParentID: module.ID, TargetType: model.MenuTargetTypeGroup})
		if err != nil {
			return err
		}
		importedInDirectory, err := ImportDefinitionInDirectory(tx, actor.UID, "customer.csv", strings.NewReader(strings.Replace(csv, "group_import_customer", "group_directory_customer", 1)), nil, module.ID, directory.ID)
		if err != nil {
			return err
		}
		list, err = ListEntitiesByDirectory(tx, 1, 20, "", -1, actor.UID, nil, true, &module.ID, &directory.ID)
		if err != nil {
			return err
		}
		if list.Total != 1 || len(list.List) != 1 || list.List[0].ID != importedInDirectory.EntityID || list.List[0].DirectoryID != directory.ID {
			t.Fatalf("imported directory entity = %+v", list)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestFixedFlowModuleIsSeparateFromEntityGroups(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	actor := system.Actor{UID: 1, IsSuper: true}
	if err := transaction(func(tx *gorm.DB) error {
		var fixed model.Menu
		if err := tx.Where("target_type = ? AND target_key = ?", model.MenuTargetTypePage, model.MenuPageFlows).First(&fixed).Error; err != nil {
			return err
		}
		if fixed.ParentID != 0 || fixed.IsEntityGroup || fixed.Path != "/app/flows" {
			t.Fatalf("fixed flow module = %+v", fixed)
		}
		visible, err := system.ListMenuTree(tx, actor)
		if err != nil {
			return err
		}
		found := false
		for _, root := range visible {
			if root.ID == fixed.ID {
				found = true
			}
		}
		if !found {
			t.Fatal("empty fixed flow module is missing")
		}
		if _, err := CreateEntity(tx, actor.UID, CreateInput{Name: "无效归属", APIName: "invalid_group_entity", ModuleID: fixed.ID}); !errors.Is(err, system.ErrEntityMenuModuleRequired) {
			t.Fatalf("entity assigned to fixed flow module: %v", err)
		}
		module, err := system.CreateMenu(tx, actor, system.CreateMenuInput{Title: "CRM", TargetType: model.MenuTargetTypeGroup})
		if err != nil {
			return err
		}
		if !module.IsEntityGroup {
			t.Fatal("CRM should be an entity group")
		}
		customer, err := CreateEntity(tx, actor.UID, CreateInput{Name: "客户", APIName: "fixed_flow_entity", ModuleID: module.ID})
		if err != nil {
			return err
		}
		if err := tx.Model(customer).Update("status", model.EntityStatusPublished).Error; err != nil {
			return err
		}
		flow := model.FlowDefinition{Name: "销售审批", APIName: "fixed_flow_test", EntityID: customer.ID, Status: model.FlowStatusPublished, FormMode: model.FlowFormModeReference}
		if err := tx.Create(&flow).Error; err != nil {
			return err
		}
		input := system.CreateMenuInput{Title: flow.Name, TargetType: model.MenuTargetTypeFlow, TargetID: flow.ID, ParentID: module.ID}
		if _, err := system.CreateMenu(tx, actor, input); !errors.Is(err, system.ErrFlowMenuModuleRequired) {
			t.Fatalf("flow assigned to entity group: %v", err)
		}
		input.ParentID = 0
		menu, err := system.CreateMenu(tx, actor, input)
		if err != nil {
			return err
		}
		if menu.ParentID != fixed.ID || menu.IsEntityGroup {
			t.Fatalf("flow menu = %+v", menu)
		}
		group, err := system.CreateMenu(tx, actor, system.CreateMenuInput{ParentID: fixed.ID, Title: "销售流程", TargetType: model.MenuTargetTypeGroup})
		if err != nil {
			return err
		}
		if _, err := system.UpdateMenu(tx, actor, menu.ID, system.UpdateMenuInput{ParentID: &group.ID}); err != nil {
			return err
		}
		if _, err := system.UpdateMenu(tx, actor, group.ID, system.UpdateMenuInput{ParentID: &module.ID}); !errors.Is(err, system.ErrFlowMenuModuleRequired) {
			t.Fatalf("flow group moved outside fixed module: %v", err)
		}
		if err := system.DeleteMenu(tx, actor, fixed.ID); !errors.Is(err, system.ErrFixedFlowMenu) {
			t.Fatalf("delete fixed root: %v", err)
		}
		role := model.Role{Name: "流程使用者", Code: "fixed_flow_role", Status: 1}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.UserRole{UserID: 42, RoleID: role.ID}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.RoleMenu{RoleID: role.ID, MenuID: menu.ID}).Error; err != nil {
			return err
		}
		checkActor := system.Actor{UID: 42}
		roots, err := system.ListMenuTree(tx, checkActor)
		if err != nil {
			return err
		}
		if len(roots) != 1 || roots[0].ID != fixed.ID || len(roots[0].Children) != 1 || roots[0].Children[0].ID != group.ID || len(roots[0].Children[0].Children) != 1 || roots[0].Children[0].Children[0].ID != menu.ID {
			t.Fatalf("authorized flow menu = %+v", roots)
		}
		hidden := 0
		if _, err := system.UpdateMenu(tx, actor, fixed.ID, system.UpdateMenuInput{Status: &hidden}); err != nil {
			return err
		}
		roots, err = system.ListMenuTree(tx, checkActor)
		if err != nil {
			return err
		}
		if len(roots) != 0 {
			t.Fatalf("hidden fixed menu = %+v", roots)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
