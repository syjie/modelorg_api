package support

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/system"

	"github.com/gabriel-vasile/mimetype"
	"gorm.io/gorm"
)

// MaxAttachmentSize 单附件大小上限（50MB）。
const MaxAttachmentSize int64 = 50 << 20

var extPattern = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

// AttachmentDTO 附件对外数据结构。
type AttachmentDTO struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	OriginalName string    `json:"original_name"`
	Mime         string    `json:"mime"`
	Ext          string    `json:"ext"`
	Size         int64     `json:"size"`
	EntityID     int64     `json:"entity_id"`
	RecordID     int64     `json:"record_id"`
	UploadUID    int64     `json:"upload_uid"`
	CreateTime   time.Time `json:"create_time"`
}

// UploadInput 附件上传入参。
type UploadInput struct {
	OriginalName string
	Mime         string
	Size         int64
	Reader       io.Reader
	EntityID     int64
	RecordID     int64
}

// AttachmentFilter 附件列表查询条件（ids 优先于 entity/record）。
type AttachmentFilter struct {
	IDs      []int64
	EntityID int64
	RecordID int64
}

// AttachmentStream 附件下载流信息。
type AttachmentStream struct {
	Attachment *model.Attachment
	File       *os.File
	Path       string
}

// UploadAttachment 上传附件到本地磁盘并写入元数据（含审计）。
func UploadAttachment(db *gorm.DB, uid int64, dir string, in UploadInput) (*AttachmentDTO, error) {
	if in.EntityID < 0 || in.RecordID < 0 {
		return nil, errors.New("entity_id/record_id 不能为负数")
	}
	originalName := sanitizeOriginalName(in.OriginalName)
	if originalName == "" {
		return nil, ErrInvalidFileName
	}
	ext, err := normalizeExt(originalName)
	if err != nil {
		return nil, err
	}
	storedName, err := generateStoredName(ext)
	if err != nil {
		return nil, err
	}
	if in.Reader == nil {
		return nil, errors.New("上传文件为空")
	}
	if in.Size > MaxAttachmentSize {
		return nil, ErrAttachmentTooLarge
	}
	if dir == "" {
		dir = AttachmentDir()
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	subDir := filepath.Join(now.Format("2006"), now.Format("01"))
	relPath := path.Join(now.Format("2006"), now.Format("01"), storedName)
	targetDir := filepath.Join(absDir, subDir)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return nil, err
	}

	tmp, err := os.CreateTemp(targetDir, ".upload-*")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	written, copyErr := io.Copy(tmp, io.LimitReader(in.Reader, MaxAttachmentSize+1))
	closeErr := tmp.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return nil, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return nil, closeErr
	}
	if written > MaxAttachmentSize {
		_ = os.Remove(tmpPath)
		return nil, ErrAttachmentTooLarge
	}

	finalPath := filepath.Join(targetDir, storedName)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}

	a := &model.Attachment{
		Name:         storedName,
		OriginalName: originalName,
		Mime:         resolveAttachmentMime(in.Mime, finalPath),
		Ext:          ext,
		Size:         written,
		StoragePath:  relPath,
		EntityID:     in.EntityID,
		RecordID:     in.RecordID,
		UploadUID:    uid,
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(a).Error; err != nil {
			return err
		}
		return audit.Record(tx, model.Attachment{}.TableName(), a.ID, model.LogEventAdd, "file", "", a.OriginalName, uid)
	}); err != nil {
		_ = os.Remove(finalPath)
		return nil, err
	}
	dto := toAttachmentDTO(a)
	return &dto, nil
}

// GetAttachment 查询附件元数据（不含已软删）。
func GetAttachment(db *gorm.DB, id int64) (*AttachmentDTO, error) {
	var a model.Attachment
	if err := db.Where("id = ? AND is_deleted = false", id).First(&a).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAttachmentNotFound
		}
		return nil, err
	}
	dto := toAttachmentDTO(&a)
	return &dto, nil
}

// OpenAttachment 打开附件文件流，供 Handler 输出下载。
func OpenAttachment(db *gorm.DB, dir string, id int64) (*AttachmentStream, error) {
	var a model.Attachment
	if err := db.Where("id = ? AND is_deleted = false", id).First(&a).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAttachmentNotFound
		}
		return nil, err
	}
	if dir == "" {
		dir = AttachmentDir()
	}
	filePath, err := safeJoin(dir, a.StoragePath)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrFileNotFound
		}
		return nil, err
	}
	return &AttachmentStream{Attachment: &a, File: f, Path: filePath}, nil
}

// ListAttachments 按 ids 或 entity_id/record_id 查询未删除附件。
func ListAttachments(db *gorm.DB, filter AttachmentFilter) ([]AttachmentDTO, error) {
	result := make([]AttachmentDTO, 0)
	if len(filter.IDs) > 0 {
		ids := uniquePositiveIDs(filter.IDs)
		if len(ids) == 0 {
			return result, nil
		}
		var rows []model.Attachment
		if err := db.Where("id IN ? AND is_deleted = false", ids).Find(&rows).Error; err != nil {
			return nil, err
		}
		byID := make(map[int64]model.Attachment, len(rows))
		for _, row := range rows {
			byID[row.ID] = row
		}
		for _, id := range ids {
			if row, ok := byID[id]; ok {
				result = append(result, toAttachmentDTO(&row))
			}
		}
		return result, nil
	}
	if filter.EntityID <= 0 && filter.RecordID <= 0 {
		return nil, ErrQueryRequired
	}
	q := db.Where("is_deleted = false")
	if filter.EntityID > 0 {
		q = q.Where("entity_id = ?", filter.EntityID)
	}
	if filter.RecordID > 0 {
		q = q.Where("record_id = ?", filter.RecordID)
	}
	var rows []model.Attachment
	if err := q.Order("create_time asc, id asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		result = append(result, toAttachmentDTO(&rows[i]))
	}
	return result, nil
}

// DeleteAttachment 软删除附件（仅上传者或超管），保留磁盘文件。
func DeleteAttachment(db *gorm.DB, uid int64, isSuper bool, id int64) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var a model.Attachment
		if err := tx.Where("id = ? AND is_deleted = false", id).First(&a).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAttachmentNotFound
			}
			return err
		}
		if a.RecordID > 0 {
			return fmt.Errorf("%w：已绑定业务记录的附件须从记录中移除", ErrForbidden)
		}
		if !isSuper && a.UploadUID != uid {
			return fmt.Errorf("%w：仅上传者或超管可删除附件", ErrForbidden)
		}
		res := tx.Model(&model.Attachment{}).Where("id = ? AND is_deleted = false", id).Update("is_deleted", true)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrAttachmentNotFound
		}
		return audit.Record(tx, model.Attachment{}.TableName(), id, model.LogEventDelete, "is_deleted", "0", "1", uid)
	})
}

func toAttachmentDTO(a *model.Attachment) AttachmentDTO {
	return AttachmentDTO{
		ID:           a.ID,
		Name:         a.Name,
		OriginalName: a.OriginalName,
		Mime:         a.Mime,
		Ext:          a.Ext,
		Size:         a.Size,
		EntityID:     a.EntityID,
		RecordID:     a.RecordID,
		UploadUID:    a.UploadUID,
		CreateTime:   a.CreateTime,
	}
}

// sanitizeOriginalName 取上传文件基础名，剔除路径与不可见控制字符。
func sanitizeOriginalName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	name = strings.TrimSpace(name)
	if name == "." || name == ".." || name == "/" || name == "" {
		return ""
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	if utf8.RuneCountInString(name) > 255 {
		runes := []rune(name)
		name = string(runes[:255])
	}
	return name
}

// normalizeExt 提取并校验小写扩展名（无扩展名返回空串，非法扩展名报错）。
func normalizeExt(filename string) (string, error) {
	base := path.Base(strings.ReplaceAll(filename, "\\", "/"))
	if base == "" || base == "." || base == ".." {
		return "", ErrInvalidFileName
	}
	dot := strings.LastIndex(base, ".")
	if dot <= 0 || dot == len(base)-1 {
		return "", nil
	}
	ext := strings.ToLower(base[dot+1:])
	if !extPattern.MatchString(ext) {
		return "", fmt.Errorf("%w：%s", ErrInvalidExtension, ext)
	}
	return ext, nil
}

// generateStoredName 生成随机 UUID 文件名并保留扩展名。
func generateStoredName(ext string) (string, error) {
	if ext != "" {
		ext = strings.ToLower(strings.TrimPrefix(ext, "."))
		if !extPattern.MatchString(ext) {
			return "", fmt.Errorf("%w：%s", ErrInvalidExtension, ext)
		}
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	name := fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	if ext != "" {
		name += "." + ext
	}
	return name, nil
}

func resolveAttachmentMime(_ string, filePath string) string {
	detected, err := mimetype.DetectFile(filePath)
	if err != nil {
		return "application/octet-stream"
	}
	return strings.SplitN(detected.String(), ";", 2)[0]
}

func safeJoin(dir, storagePath string) (string, error) {
	if strings.TrimSpace(storagePath) == "" {
		return "", ErrInvalidStoragePath
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	clean := filepath.Clean(filepath.FromSlash(storagePath))
	if filepath.IsAbs(clean) {
		return "", ErrInvalidStoragePath
	}
	absPath := filepath.Join(absDir, clean)
	rel, err := filepath.Rel(absDir, absPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", ErrInvalidStoragePath
	}
	return absPath, nil
}

func uniquePositiveIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// CheckAttachmentAccess reuses record and field authorization for metadata and bytes.
func CheckAttachmentAccess(db *gorm.DB, attachment AttachmentDTO, actor system.Actor, deptID int64) error {
	if err := entity.CheckAttachmentReadAccess(db, model.Attachment{
		ID: attachment.ID, EntityID: attachment.EntityID, RecordID: attachment.RecordID, UploadUID: attachment.UploadUID,
	}, actor, deptID); err != nil {
		if errors.Is(err, entity.ErrNoPermission) || errors.Is(err, entity.ErrRecordNotFound) || errors.Is(err, entity.ErrEntityNotFound) || errors.Is(err, system.ErrRuntimeForbidden) {
			return ErrForbidden
		}
		return err
	}
	return nil
}

// CheckAttachmentUpload verifies any client supplied target context.
func CheckAttachmentUpload(db *gorm.DB, actor system.Actor, deptID, entityID, recordID int64) error {
	if entityID == 0 {
		if recordID != 0 {
			return ErrForbidden
		}
		return nil
	}
	if err := entity.CheckRuntimeSchemaAccess(db, actor, entityID); err != nil {
		return err
	}
	detail, err := entity.GetEntity(db, entityID)
	if err != nil {
		return err
	}
	operation := "can_create"
	if recordID != 0 {
		operation = "can_edit"
	}
	if err := entity.CanAccessEntity(db, detail.Entity, actor.UID, actor.IsSuper, operation); err != nil {
		if recordID != 0 || !errors.Is(err, entity.ErrNoPermission) {
			return err
		}
		if err := entity.CanAccessEntity(db, detail.Entity, actor.UID, actor.IsSuper, "can_edit"); err != nil {
			return err
		}
	}
	if recordID != 0 {
		_, err = entity.GetRecord(db, detail.Entity, detail.Fields, detail.Relations, recordID, actor.UID, deptID, actor.IsSuper)
	}
	return err
}
