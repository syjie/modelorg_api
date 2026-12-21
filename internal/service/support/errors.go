package support

import (
	"errors"
	"os"
	"strings"
)

// 支撑模块业务错误（Handler 依据 errors.Is 映射业务码）。
var (
	ErrAttachmentNotFound     = errors.New("附件不存在")
	ErrAttachmentTooLarge     = errors.New("文件大小超过 50MB 上限")
	ErrFileNotFound           = errors.New("附件文件不存在")
	ErrInvalidFileName        = errors.New("文件名不合法")
	ErrInvalidExtension       = errors.New("文件扩展名不合法")
	ErrInvalidStoragePath     = errors.New("附件存储路径不合法")
	ErrQueryRequired          = errors.New("缺少查询条件：ids 或 entity_id/record_id")
	ErrForbidden              = errors.New("无权限操作")
	ErrMessageNotFound        = errors.New("消息不存在")
	ErrMessageTitleRequired   = errors.New("消息标题不能为空")
	ErrMessageContentRequired = errors.New("消息内容不能为空")
	ErrMessageReceiverInvalid = errors.New("接收人不能为空")
	ErrMessageReceiverMissing = errors.New("接收人不存在")
	ErrMessageTypeInvalid     = errors.New("消息类型不合法：system | todo | audit")
	ErrMessageTitleTooLong    = errors.New("消息标题不能超过 255 个字符")
	ErrMessageBizTypeTooLong  = errors.New("业务类型不能超过 64 个字符")
	ErrUnsupportedFormat      = errors.New("不支持的文件格式")
	ErrImportFileTooLarge     = errors.New("导入文件大小超过 50MB 上限")
	ErrEmptyImportFile        = errors.New("导入文件为空或缺少表头")
	ErrNoMatchedHeader        = errors.New("表头未匹配到任何字段")
)

// DefaultAttachmentDir 默认附件存储目录。
const DefaultAttachmentDir = "./uploads"

// AttachmentDir 读取附件存储目录（环境变量 ATTACHMENT_DIR，默认 ./uploads）。
func AttachmentDir() string {
	if v := strings.TrimSpace(os.Getenv("ATTACHMENT_DIR")); v != "" {
		return v
	}
	return DefaultAttachmentDir
}
