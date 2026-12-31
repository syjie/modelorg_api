package handler

import (
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/support"
	"modelorg-api/internal/service/system"
	"modelorg-api/internal/service/workflow"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// RegisterAttachmentRoutes 注册附件相关路由。
func RegisterAttachmentRoutes(authed *gin.RouterGroup, db *gorm.DB) {
	dir := support.AttachmentDir()
	authed.POST("/attachments", AttachmentUpload(db, dir))
	authed.GET("/attachments", AttachmentList(db))
	authed.GET("/attachments/:id/meta", AttachmentMeta(db))
	authed.GET("/attachments/:id", AttachmentDownload(db, dir))
	authed.DELETE("/attachments/:id", AttachmentDelete(db))
}

// RegisterMessageRoutes 注册站内消息相关路由。
func RegisterMessageRoutes(authed *gin.RouterGroup, db *gorm.DB) {
	authed.GET("/messages", MessageList(db))
	authed.GET("/messages/unread-count", MessageUnreadCount(db))
	authed.POST("/messages", MessageSend(db))
	authed.POST("/messages/read-all", MessageReadAll(db))
	authed.POST("/messages/:id/read", MessageRead(db))
	authed.DELETE("/messages/:id", MessageDelete(db))
}

// RegisterEntityTransferRoutes 注册实体导入导出相关路由。
func RegisterEntityTransferRoutes(authed *gin.RouterGroup, db *gorm.DB) {
	authed.GET("/entity/:id/export", EntityExport(db))
	authed.GET("/entity/:id/import-template", EntityImportTemplate(db))
	authed.POST("/entity/:id/import", EntityImport(db))
}

func supportErr(c *gin.Context, err error) {
	switch {
	case errors.Is(err, entity.ErrEntityNotFound),
		errors.Is(err, entity.ErrRecordNotFound),
		errors.Is(err, support.ErrAttachmentNotFound),
		errors.Is(err, support.ErrFileNotFound),
		errors.Is(err, support.ErrMessageNotFound):
		response.Error(c, 404, err.Error())
	case errors.Is(err, entity.ErrNoPermission),
		errors.Is(err, support.ErrForbidden):
		response.Error(c, 403, err.Error())
	case errors.Is(err, system.ErrRuntimeForbidden):
		response.Error(c, 403, err.Error())
	default:
		response.Error(c, 400, err.Error())
	}
}

// AttachmentUpload 上传附件（multipart file + 可选 entity_id/record_id）。
func AttachmentUpload(db *gorm.DB, dir string) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, support.MaxAttachmentSize+(2<<20))
		if err := c.Request.ParseMultipartForm(8 << 20); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "too large") {
				supportErr(c, support.ErrAttachmentTooLarge)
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
			response.Error(c, 400, "缺少上传文件（multipart 字段 file）")
			return
		}
		entityID, err := formOrQueryInt(c, "entity_id")
		if err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		recordID, err := formOrQueryInt(c, "record_id")
		if err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		if err := support.CheckAttachmentUpload(db, systemActor(c), u.DeptID, entityID, recordID); err != nil {
			entityErr(c, err)
			return
		}
		src, err := fh.Open()
		if err != nil {
			response.Error(c, 400, "读取上传文件失败："+err.Error())
			return
		}
		defer src.Close()
		dto, err := support.UploadAttachment(db, u.UID, dir, support.UploadInput{
			OriginalName: fh.Filename,
			Mime:         fh.Header.Get("Content-Type"),
			Size:         fh.Size,
			Reader:       src,
			EntityID:     entityID,
			RecordID:     recordID,
		})
		if err != nil {
			supportErr(c, err)
			return
		}
		response.OK(c, dto)
	}
}

// AttachmentDownload 下载附件文件流（不套 {code,msg,data}）。
func AttachmentDownload(db *gorm.DB, dir string) gin.HandlerFunc {
	return func(c *gin.Context) {
		dto, err := support.GetAttachment(db, pathID(c))
		if err != nil {
			supportErr(c, err)
			return
		}
		if err := checkAttachmentRequestAccess(c, db, *dto); err != nil {
			supportErr(c, err)
			return
		}
		st, err := support.OpenAttachment(db, dir, pathID(c))
		if err != nil {
			supportErr(c, err)
			return
		}
		defer st.File.Close()
		info, err := st.File.Stat()
		if err != nil {
			supportErr(c, err)
			return
		}
		contentType := st.Attachment.Mime
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		c.Header("Content-Type", contentType)
		c.Header("Content-Disposition", attachmentDisposition(st.Attachment.OriginalName, st.Attachment.Name))
		c.Header("X-Content-Type-Options", "nosniff")
		http.ServeContent(c.Writer, c.Request, st.Attachment.OriginalName, info.ModTime(), st.File)
	}
}

// AttachmentMeta 查询附件元数据。
func AttachmentMeta(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		dto, err := support.GetAttachment(db, pathID(c))
		if err != nil {
			supportErr(c, err)
			return
		}
		if err := checkAttachmentRequestAccess(c, db, *dto); err != nil {
			supportErr(c, err)
			return
		}
		response.OK(c, dto)
	}
}

// AttachmentList 按 ids 或 entity_id/record_id 查询附件列表。
func AttachmentList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var filter support.AttachmentFilter
		if raw := strings.TrimSpace(c.Query("ids")); raw != "" {
			ids, err := parseIDList(raw)
			if err != nil {
				response.Error(c, 400, "参数错误："+err.Error())
				return
			}
			filter.IDs = ids
		} else {
			entityID, err := parseOptionalNonNegativeInt(c.Query("entity_id"), "entity_id")
			if err != nil {
				response.Error(c, 400, "参数错误："+err.Error())
				return
			}
			recordID, err := parseOptionalNonNegativeInt(c.Query("record_id"), "record_id")
			if err != nil {
				response.Error(c, 400, "参数错误："+err.Error())
				return
			}
			filter.EntityID = entityID
			filter.RecordID = recordID
		}
		list, err := support.ListAttachments(db, filter)
		if err != nil {
			supportErr(c, err)
			return
		}
		visible := make([]support.AttachmentDTO, 0, len(list))
		for _, item := range list {
			if err := checkAttachmentRequestAccess(c, db, item); err != nil {
				if errors.Is(err, support.ErrForbidden) {
					continue
				}
				supportErr(c, err)
				return
			}
			visible = append(visible, item)
		}
		response.OK(c, gin.H{"list": visible})
	}
}

// AttachmentDelete 软删除附件（仅上传者或超管）。
func AttachmentDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		id := pathID(c)
		if err := support.DeleteAttachment(db, u.UID, u.IsSuper, id); err != nil {
			supportErr(c, err)
			return
		}
		response.OK(c, gin.H{"id": id})
	}
}

// MessageList 分页查询当前用户收到的站内消息。
func MessageList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		unread := strings.TrimSpace(c.Query("unread"))
		unreadOnly := unread == "1" || strings.EqualFold(unread, "true")
		res, err := support.ListMessages(db, u.UID, page, limit, unreadOnly)
		if err != nil {
			supportErr(c, err)
			return
		}
		response.OK(c, res)
	}
}

// MessageUnreadCount 查询当前用户未读消息数。
func MessageUnreadCount(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		count, err := support.UnreadMessageCount(db, u.UID)
		if err != nil {
			supportErr(c, err)
			return
		}
		response.OK(c, gin.H{"count": count})
	}
}

// MessageSend 发送站内消息（支持批量接收人）。
func MessageSend(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		var req struct {
			Title        string  `json:"title"`
			Content      string  `json:"content"`
			Type         string  `json:"type"`
			ReceiverUIDs []int64 `json:"receiver_uids"`
			BizType      string  `json:"biz_type"`
			BizID        int64   `json:"biz_id"`
		}
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		ids, err := support.SendMessage(db, u.UID, u.DeptID, u.IsSuper, support.SendMessageInput{
			Title:        req.Title,
			Content:      req.Content,
			Type:         req.Type,
			ReceiverUIDs: req.ReceiverUIDs,
			BizType:      req.BizType,
			BizID:        req.BizID,
		})
		if err != nil {
			supportErr(c, err)
			return
		}
		response.OK(c, gin.H{"ids": ids})
	}
}

// MessageRead 标记单条消息已读。
func MessageRead(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		id := pathID(c)
		if err := support.MarkMessageRead(db, u.UID, id); err != nil {
			supportErr(c, err)
			return
		}
		response.OK(c, gin.H{"id": id})
	}
}

// MessageReadAll 当前用户全部消息置为已读。
func MessageReadAll(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		updated, err := support.MarkAllMessagesRead(db, u.UID)
		if err != nil {
			supportErr(c, err)
			return
		}
		response.OK(c, gin.H{"updated": updated})
	}
}

// MessageDelete 删除单条消息（仅接收者，软删）。
func MessageDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		id := pathID(c)
		if err := support.DeleteMessage(db, u.UID, id); err != nil {
			supportErr(c, err)
			return
		}
		response.OK(c, gin.H{"id": id})
	}
}

// EntityExport 导出实体记录为 xlsx 文件流。
func EntityExport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
			supportErr(c, err)
			return
		}
		format := strings.ToLower(strings.TrimSpace(c.DefaultQuery("format", "xlsx")))
		if format != "xlsx" {
			supportErr(c, support.ErrUnsupportedFormat)
			return
		}
		var filters map[string]any
		if raw := c.Query("filters"); raw != "" {
			if err := decodeJSONStringUseNumber(raw, &filters); err != nil {
				response.Error(c, 400, "filters 不是合法 JSON")
				return
			}
		}
		file, err := support.ExportEntity(db, entityID, u.UID, u.DeptID, u.IsSuper,
			c.Query("keyword"), filters, c.Query("sort"))
		if err != nil {
			supportErr(c, err)
			return
		}
		writeTransferFile(c, file)
	}
}

// EntityImportTemplate 下载实体导入模板（xlsx 文件流）。
func EntityImportTemplate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
			supportErr(c, err)
			return
		}
		format := strings.ToLower(strings.TrimSpace(c.DefaultQuery("format", "xlsx")))
		if format != "xlsx" {
			supportErr(c, support.ErrUnsupportedFormat)
			return
		}
		file, err := support.ExportImportTemplate(db, entityID, u.UID, u.IsSuper)
		if err != nil {
			supportErr(c, err)
			return
		}
		writeTransferFile(c, file)
	}
}

// EntityImport 导入实体记录（xlsx/csv multipart file）。
func EntityImport(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
			supportErr(c, err)
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, support.MaxImportFileSize+(2<<20))
		if err := c.Request.ParseMultipartForm(8 << 20); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "too large") {
				supportErr(c, support.ErrImportFileTooLarge)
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
		src, err := fh.Open()
		if err != nil {
			response.Error(c, 400, "读取导入文件失败："+err.Error())
			return
		}
		defer src.Close()
		res, err := support.ImportEntity(db, entityID, u.UID, u.DeptID, u.IsSuper, fh.Filename, src)
		if err != nil {
			supportErr(c, err)
			return
		}
		response.OK(c, res)
	}
}

func writeTransferFile(c *gin.Context, file *support.TransferFile) {
	c.Header("Content-Type", file.ContentType)
	c.Header("Content-Disposition", attachmentDisposition(file.Filename, "download.xlsx"))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, file.ContentType, file.Data)
}

func attachmentDisposition(originalName, fallbackName string) string {
	name := strings.TrimSpace(originalName)
	if name == "" {
		name = strings.TrimSpace(fallbackName)
	}
	if name == "" {
		name = "download"
	}
	if v := mime.FormatMediaType("attachment", map[string]string{"filename": name}); v != "" {
		return v
	}
	return "attachment"
}

func parseIDList(raw string) ([]int64, error) {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	out := make([]int64, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, fmt.Errorf("ids 不合法：%s", raw)
		}
		id, err := strconv.ParseInt(p, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("ids 不合法：%s", raw)
		}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("ids 不能为空")
	}
	return out, nil
}

func parseOptionalNonNegativeInt(raw, name string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("%s 必须是非负整数", name)
	}
	return v, nil
}

func formOrQueryInt(c *gin.Context, key string) (int64, error) {
	raw := strings.TrimSpace(c.PostForm(key))
	if raw == "" {
		raw = strings.TrimSpace(c.Query(key))
	}
	return parseOptionalNonNegativeInt(raw, key)
}

func checkAttachmentRequestAccess(c *gin.Context, db *gorm.DB, attachment support.AttachmentDTO) error {
	if raw := c.Query("instance_id"); raw != "" && attachment.RecordID > 0 {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			return support.ErrForbidden
		}
		if err := workflow.CheckInstanceAttachmentAccess(db, flowActor(c), id, attachment.EntityID, attachment.RecordID, attachment.ID); err != nil {
			if errors.Is(err, entity.ErrNoPermission) || errors.Is(err, workflow.ErrNoPermission) {
				return support.ErrForbidden
			}
			return err
		}
		return nil
	}
	return support.CheckAttachmentAccess(db, attachment, systemActor(c), cur(c).DeptID)
}
