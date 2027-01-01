package handler

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/system"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// RegisterSystemAppRoutes 注册应用端系统只读能力：应用菜单树、用户/部门选项。
func RegisterSystemAppRoutes(authed *gin.RouterGroup, db *gorm.DB) {
	authed.GET("/menus", SystemMenuList(db))
	authed.GET("/users", SystemUserList(db))
	authed.GET("/depts", SystemDeptList(db))
}

// RegisterSystemAdminRoutes 注册管理端系统管理路由（期望已挂载超管中间件）。
func RegisterSystemAdminRoutes(admin *gin.RouterGroup, db *gorm.DB) {
	admin.GET("/users/import-template", SystemUserImportTemplate(db))
	admin.POST("/users/import", SystemUserImport(db))
	admin.GET("/users", SystemUserList(db))
	admin.POST("/users", SystemUserCreate(db))
	admin.PUT("/users/:id", SystemUserUpdate(db))
	admin.POST("/users/:id/reset-password", SystemUserResetPassword(db))
	admin.DELETE("/users/:id", SystemUserDisable(db))

	admin.GET("/depts", SystemDeptList(db))
	admin.POST("/depts", SystemDeptCreate(db))
	admin.PUT("/depts/:id", SystemDeptUpdate(db))
	admin.DELETE("/depts/:id", SystemDeptDelete(db))

	admin.GET("/roles", SystemRoleList(db))
	admin.POST("/roles", SystemRoleCreate(db))
	admin.PUT("/roles/:id", SystemRoleUpdate(db))
	admin.DELETE("/roles/:id", SystemRoleDelete(db))
	admin.PUT("/roles/:id/menus", SystemRoleMenusSave(db))

	admin.GET("/menus", SystemMenuAdminList(db))
	admin.POST("/menus", SystemMenuCreate(db))
	admin.PUT("/menus/sort", SystemMenuSort(db))
	admin.PUT("/menus/:id", SystemMenuUpdate(db))
	admin.DELETE("/menus/:id", SystemMenuDelete(db))

	admin.GET("/logs", SystemLogList(db))
}

// RegisterSystemLegacyAdminRoutes 保留旧系统管理路由作为兼容别名（期望已挂载超管中间件）。
// GET /menus、/users、/depts 由应用端只读路由承接，不在此重复注册。
func RegisterSystemLegacyAdminRoutes(legacy *gin.RouterGroup, db *gorm.DB) {
	legacy.GET("/users/import-template", SystemUserImportTemplate(db))
	legacy.POST("/users/import", SystemUserImport(db))
	legacy.POST("/users", SystemUserCreate(db))
	legacy.PUT("/users/:id", SystemUserUpdate(db))
	legacy.POST("/users/:id/reset-password", SystemUserResetPassword(db))
	legacy.DELETE("/users/:id", SystemUserDisable(db))

	legacy.POST("/depts", SystemDeptCreate(db))
	legacy.PUT("/depts/:id", SystemDeptUpdate(db))
	legacy.DELETE("/depts/:id", SystemDeptDelete(db))

	legacy.GET("/roles", SystemRoleList(db))
	legacy.POST("/roles", SystemRoleCreate(db))
	legacy.PUT("/roles/:id", SystemRoleUpdate(db))
	legacy.DELETE("/roles/:id", SystemRoleDelete(db))
	legacy.PUT("/roles/:id/menus", SystemRoleMenusSave(db))

	legacy.POST("/menus", SystemMenuCreate(db))
	legacy.PUT("/menus/:id", SystemMenuUpdate(db))
	legacy.DELETE("/menus/:id", SystemMenuDelete(db))

	legacy.GET("/logs", SystemLogList(db))
}

func systemActor(c *gin.Context) system.Actor {
	u := cur(c)
	return system.Actor{UID: u.UID, IsSuper: u.IsSuper}
}

func systemPathID(c *gin.Context) (int64, error) {
	id := pathID(c)
	if id <= 0 {
		return 0, errors.New("参数错误：id 不合法")
	}
	return id, nil
}

func systemQueryInt(c *gin.Context, key string, def int) (int, error) {
	raw := c.Query(key)
	if raw == "" {
		return def, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("参数错误：%s 必须是整数", key)
	}
	return value, nil
}

func systemQueryID(c *gin.Context, key string) (int64, error) {
	raw := c.Query(key)
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("参数错误：%s 不合法", key)
	}
	return value, nil
}

func systemQueryOptionalID(c *gin.Context, key string) (*int64, error) {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return nil, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 0 {
		return nil, fmt.Errorf("参数错误：%s 不合法", key)
	}
	return &value, nil
}

func systemQueryStatus(c *gin.Context, key string) (*int, error) {
	raw := c.Query(key)
	if raw == "" {
		return nil, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || (value != 0 && value != 1) {
		return nil, fmt.Errorf("参数错误：%s 只能是 0 或 1", key)
	}
	return &value, nil
}

func systemErrCode(err error) int {
	switch {
	case errors.Is(err, system.ErrForbidden):
		return 403
	case errors.Is(err, system.ErrRuntimeForbidden):
		return 403
	case errors.Is(err, system.ErrUserNotFound),
		errors.Is(err, system.ErrDeptNotFound),
		errors.Is(err, system.ErrRoleNotFound),
		errors.Is(err, system.ErrMenuNotFound):
		return 404
	case errors.Is(err, system.ErrUsernameExists),
		errors.Is(err, system.ErrRoleCodeExists),
		errors.Is(err, system.ErrCannotDisableSelf),
		errors.Is(err, system.ErrLastSuperAdmin),
		errors.Is(err, system.ErrDeptHasChildren),
		errors.Is(err, system.ErrDeptHasUsers),
		errors.Is(err, system.ErrRoleBoundUsers),
		errors.Is(err, system.ErrMenuHasChildren),
		errors.Is(err, system.ErrMenuHasEntities),
		errors.Is(err, system.ErrEntityMenuManaged),
		errors.Is(err, system.ErrMenuOrderChanged),
		errors.Is(err, system.ErrMenuButtonKeyExists),
		errors.Is(err, system.ErrFixedFlowMenu),
		errors.Is(err, system.ErrDeptParentCycle),
		errors.Is(err, system.ErrMenuParentCycle):
		return 409
	case errors.Is(err, system.ErrUsernameRequired),
		errors.Is(err, system.ErrNicknameRequired),
		errors.Is(err, system.ErrPasswordTooShort),
		errors.Is(err, system.ErrPasswordTooLong),
		errors.Is(err, system.ErrInvalidStatus),
		errors.Is(err, system.ErrInvalidDeptID),
		errors.Is(err, system.ErrInvalidLeaderID),
		errors.Is(err, system.ErrInvalidParentID),
		errors.Is(err, system.ErrDeptNameRequired),
		errors.Is(err, system.ErrDeptParentNotFound),
		errors.Is(err, system.ErrLeaderNotFound),
		errors.Is(err, system.ErrRoleNameRequired),
		errors.Is(err, system.ErrRoleCodeRequired),
		errors.Is(err, system.ErrMenuTitleRequired),
		errors.Is(err, system.ErrMenuParentNotFound),
		errors.Is(err, system.ErrMenuHierarchy),
		errors.Is(err, system.ErrMenuTargetTypeInvalid),
		errors.Is(err, system.ErrMenuTargetRequired),
		errors.Is(err, system.ErrMenuTargetNotAllowed),
		errors.Is(err, system.ErrMenuPageUnknown),
		errors.Is(err, system.ErrMenuTargetUnavailable),
		errors.Is(err, system.ErrEntityMenuModuleRequired),
		errors.Is(err, system.ErrFlowMenuModuleRequired),
		errors.Is(err, system.ErrInvalidLogEvent),
		errors.Is(err, system.ErrInvalidLogTime),
		errors.Is(err, system.ErrInvalidLogTimeRange),
		errors.Is(err, system.ErrImportPasswordRequired),
		errors.Is(err, system.ErrUnsupportedImportFile),
		errors.Is(err, system.ErrEmptyImportFile),
		errors.Is(err, system.ErrImportFileTooLarge),
		errors.Is(err, system.ErrImportHeaderInvalid),
		errors.Is(err, system.ErrInvalidImportFile):
		return 400
	default:
		return 500
	}
}

func systemErr(c *gin.Context, err error) {
	code := systemErrCode(err)
	if code == 500 {
		log.Printf("system api error: %v", err)
		response.Error(c, code, "操作失败")
		return
	}
	response.Error(c, code, err.Error())
}

func systemRequireSuper(c *gin.Context) bool {
	if !cur(c).IsSuper {
		systemErr(c, system.ErrForbidden)
		return false
	}
	return true
}

// SystemUserList 用户分页筛选列表。
func SystemUserList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, err := systemQueryInt(c, "page", 1)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		limit, err := systemQueryInt(c, "limit", 20)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		deptID, err := systemQueryID(c, "dept_id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		status, err := systemQueryStatus(c, "status")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		result, err := system.ListUsers(db, system.UserListQuery{
			Page:    page,
			Limit:   limit,
			Keyword: c.Query("keyword"),
			DeptID:  deptID,
			Status:  status,
		})
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// SystemUserImportTemplate 下载用户导入模板（仅超管，xlsx 文件流）。
func SystemUserImportTemplate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !systemRequireSuper(c) {
			return
		}
		file, err := system.BuildUserImportTemplate(systemActor(c))
		if err != nil {
			systemErr(c, err)
			return
		}
		writeSystemFile(c, file.Filename, file.ContentType, file.Data)
	}
}

// SystemUserImport 批量导入用户（仅超管，multipart file + default_password）。
func SystemUserImport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !systemRequireSuper(c) {
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, system.MaxUserImportFileSize+(2<<20))
		if err := c.Request.ParseMultipartForm(8 << 20); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "too large") {
				systemErr(c, system.ErrImportFileTooLarge)
				return
			}
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		if c.Request.MultipartForm != nil {
			defer func() { _ = c.Request.MultipartForm.RemoveAll() }()
		}
		fh, err := c.FormFile("file")
		if err != nil {
			response.Error(c, 400, "缺少导入文件（multipart 字段 file）")
			return
		}
		if fh.Size > system.MaxUserImportFileSize {
			systemErr(c, system.ErrImportFileTooLarge)
			return
		}
		src, err := fh.Open()
		if err != nil {
			response.Error(c, 400, "读取上传文件失败："+err.Error())
			return
		}
		defer src.Close()
		result, err := system.ImportUsers(db, systemActor(c), system.ImportUsersInput{
			Filename:        fh.Filename,
			DefaultPassword: c.PostForm("default_password"),
			Reader:          src,
		})
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// SystemLogList 审计日志分页查询（仅超管）。
func SystemLogList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !systemRequireSuper(c) {
			return
		}
		page, err := systemQueryInt(c, "page", 1)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		limit, err := systemQueryInt(c, "limit", 20)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		uid, err := systemQueryOptionalID(c, "uid")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		pkID, err := systemQueryOptionalID(c, "pk_id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		result, err := system.ListLogs(db, systemActor(c), system.LogListQuery{
			Page:    page,
			Limit:   limit,
			Table:   c.Query("table"),
			Event:   c.Query("event"),
			UID:     uid,
			PKID:    pkID,
			Keyword: c.Query("keyword"),
			Start:   c.Query("start"),
			End:     c.Query("end"),
		})
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

func writeSystemFile(c *gin.Context, filename, contentType string, data []byte) {
	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", attachmentDisposition(filename, "download"))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, contentType, data)
}

// SystemUserCreate 新建用户。
func SystemUserCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req system.CreateUserInput
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		dto, err := system.CreateUser(db, systemActor(c), req)
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, dto)
	}
}

// SystemUserUpdate 更新用户。
func SystemUserUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := systemPathID(c)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req system.UpdateUserInput
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		dto, err := system.UpdateUser(db, systemActor(c), id, req)
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, dto)
	}
}

// SystemUserResetPassword 重置用户密码。
func SystemUserResetPassword(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := systemPathID(c)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req struct {
			Password string `json:"password"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		if err := system.ResetUserPassword(db, systemActor(c), id, req.Password); err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, gin.H{"id": id})
	}
}

// SystemUserDisable 停用用户。
func SystemUserDisable(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := systemPathID(c)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		if err := system.DisableUser(db, systemActor(c), id); err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, gin.H{"id": id})
	}
}

// SystemDeptList 部门列表。
func SystemDeptList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		list, err := system.ListDepts(db)
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, list)
	}
}

// SystemDeptCreate 新建部门。
func SystemDeptCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req system.CreateDeptInput
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		dto, err := system.CreateDept(db, systemActor(c), req)
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, dto)
	}
}

// SystemDeptUpdate 更新部门。
func SystemDeptUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := systemPathID(c)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req system.UpdateDeptInput
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		dto, err := system.UpdateDept(db, systemActor(c), id, req)
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, dto)
	}
}

// SystemDeptDelete 删除部门。
func SystemDeptDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := systemPathID(c)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		if err := system.DeleteDept(db, systemActor(c), id); err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, gin.H{"id": id})
	}
}

// SystemRoleList 角色列表。
func SystemRoleList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		list, err := system.ListRoles(db)
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, gin.H{"list": list})
	}
}

// SystemRoleCreate 新建角色。
func SystemRoleCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req system.CreateRoleInput
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		dto, err := system.CreateRole(db, systemActor(c), req)
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, dto)
	}
}

// SystemRoleUpdate 更新角色。
func SystemRoleUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := systemPathID(c)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req system.UpdateRoleInput
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		dto, err := system.UpdateRole(db, systemActor(c), id, req)
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, dto)
	}
}

// SystemRoleDelete 删除角色。
func SystemRoleDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := systemPathID(c)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		if err := system.DeleteRole(db, systemActor(c), id); err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, gin.H{"id": id})
	}
}

// SystemRoleMenusSave 全量替换角色菜单授权。
func SystemRoleMenusSave(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := systemPathID(c)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req struct {
			MenuIDs *[]int64 `json:"menu_ids"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		if req.MenuIDs == nil {
			response.Error(c, 400, "参数错误：缺少 menu_ids")
			return
		}
		if err := system.SetRoleMenus(db, systemActor(c), id, *req.MenuIDs); err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, gin.H{"id": id})
	}
}

// SystemMenuList 当前用户可见菜单树。
func SystemMenuList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		list, err := system.ListMenuTree(db, systemActor(c))
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, list)
	}
}

// SystemMenuAdminList 管理端完整菜单树（含停用菜单与已下架目标，仅超管）。
func SystemMenuAdminList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		list, err := system.ListAllMenuTree(db, systemActor(c))
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, list)
	}
}

// SystemMenuCreate 新建菜单。
func SystemMenuCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req system.CreateMenuInput
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		dto, err := system.CreateAdminMenu(db, systemActor(c), req)
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, dto)
	}
}

// SystemMenuUpdate 更新菜单。
func SystemMenuUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := systemPathID(c)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req system.UpdateMenuInput
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		dto, err := system.UpdateAdminMenu(db, systemActor(c), id, req)
		if err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, dto)
	}
}

// SystemMenuSort 批量保存同级菜单排列顺序。
func SystemMenuSort(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			ParentID int64   `json:"parent_id"`
			MenuIDs  []int64 `json:"menu_ids"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		if err := system.ReorderMenus(db, systemActor(c), req.ParentID, req.MenuIDs); err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, gin.H{"parent_id": req.ParentID})
	}
}

// SystemMenuDelete 删除菜单。
func SystemMenuDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := systemPathID(c)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		if err := system.DeleteAdminMenu(db, systemActor(c), id); err != nil {
			systemErr(c, err)
			return
		}
		response.OK(c, gin.H{"id": id})
	}
}
