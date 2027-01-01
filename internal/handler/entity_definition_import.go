package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// EntityDefinitionImportTemplate 下载实体定义导入模板（仅超管，xlsx 文件流）。
func EntityDefinitionImportTemplate() gin.HandlerFunc {
	return func(c *gin.Context) {
		file, err := entity.BuildDefinitionImportTemplate()
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		c.Header("Content-Type", file.ContentType)
		c.Header("Content-Disposition", attachmentDisposition(file.Filename, "实体导入模板.xlsx"))
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, file.ContentType, file.Data)
	}
}

// EntityDefinitionImportPreview 解析并校验实体定义文件，返回预览数据（仅超管）。
func EntityDefinitionImportPreview(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		filename, src, cleanup, ok := openDefinitionImportFile(c)
		if !ok {
			return
		}
		defer cleanup()
		var edits *entity.DefinitionImportEdits
		if raw := strings.TrimSpace(c.PostForm("definition")); raw != "" {
			parsed := &entity.DefinitionImportEdits{}
			if err := json.Unmarshal([]byte(raw), parsed); err != nil {
				response.Error(c, 400, "解析预览修改失败："+err.Error())
				return
			}
			edits = parsed
		}
		preview, err := entity.PreviewDefinitionWithEdits(db, filename, src, edits)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, preview)
	}
}

// EntityDefinitionImport 导入实体定义并批量创建实体及字段（仅超管，xls/xlsx/csv multipart file）。
func EntityDefinitionImport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		filename, src, cleanup, ok := openDefinitionImportFile(c)
		if !ok {
			return
		}
		defer cleanup()
		var edits *entity.DefinitionImportEdits
		if raw := strings.TrimSpace(c.PostForm("definition")); raw != "" {
			parsed := &entity.DefinitionImportEdits{}
			if err := json.Unmarshal([]byte(raw), parsed); err != nil {
				response.Error(c, 400, "解析预览修改失败："+err.Error())
				return
			}
			edits = parsed
		}
		var moduleID int64
		if raw := c.PostForm("module_id"); raw != "" {
			var err error
			moduleID, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || moduleID < 0 {
				response.Error(c, 400, "分组 ID 不合法")
				return
			}
		}
		var directoryID int64
		if raw := c.PostForm("directory_id"); raw != "" {
			var err error
			directoryID, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || directoryID < 0 {
				response.Error(c, 400, "目录 ID 不合法")
				return
			}
		}
		result, err := entity.ImportDefinitionInDirectory(db, u.UID, filename, src, edits, moduleID, directoryID)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

func openDefinitionImportFile(c *gin.Context) (string, io.ReadCloser, func(), bool) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, entity.MaxDefinitionImportFileSize+(2<<20))
	if err := c.Request.ParseMultipartForm(8 << 20); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "too large") {
			response.Error(c, 400, "导入文件不能超过 5MB")
			return "", nil, func() {}, false
		}
		response.Error(c, 400, "参数错误："+err.Error())
		return "", nil, func() {}, false
	}
	cleanupMultipart := func() {
		if c.Request.MultipartForm != nil {
			_ = c.Request.MultipartForm.RemoveAll()
		}
	}
	fh, err := c.FormFile("file")
	if err != nil {
		cleanupMultipart()
		response.Error(c, 400, "缺少导入文件（multipart 字段 file）")
		return "", nil, func() {}, false
	}
	if fh.Size > entity.MaxDefinitionImportFileSize {
		cleanupMultipart()
		response.Error(c, 400, "导入文件不能超过 5MB")
		return "", nil, func() {}, false
	}
	src, err := fh.Open()
	if err != nil {
		cleanupMultipart()
		response.Error(c, 400, "读取导入文件失败："+err.Error())
		return "", nil, func() {}, false
	}
	cleanup := func() {
		_ = src.Close()
		cleanupMultipart()
	}
	return fh.Filename, src, cleanup, true
}
