package external

import (
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
)

// ErrConnectionNotFound 表示外部连接不存在。
var ErrConnectionNotFound = errors.New("外部连接不存在")

// ErrOperationNotFound 表示外部操作不存在或不属于该连接。
var ErrOperationNotFound = errors.New("外部操作不存在")

// ErrValidate 表示外部连接或操作配置校验失败。
var ErrValidate = errors.New("外部连接校验失败")

// ConnectionInput 是保存外部连接的入参。
type ConnectionInput struct {
	Name          string   `json:"name"`
	BaseURL       string   `json:"base_url"`
	AllowedHosts  []string `json:"allowed_hosts"`
	CredentialRef string   `json:"credential_ref"`
	AuthHeader    string   `json:"auth_header"`
	Enabled       bool     `json:"enabled"`
	Remark        string   `json:"remark"`
}

// OperationInput 是保存外部操作的入参。
type OperationInput struct {
	Name           string         `json:"name"`
	Method         string         `json:"method"`
	Path           string         `json:"path"`
	TimeoutMs      int            `json:"timeout_ms"`
	Idempotent     bool           `json:"idempotent"`
	SampleResponse map[string]any `json:"sample_response"`
	Enabled        bool           `json:"enabled"`
}

// ConnectionView 返回外部连接及其操作。
type ConnectionView struct {
	model.ExternalConnection
	Operations []model.ExternalOperation `json:"operations"`
}

// ListConnections 返回管理员维护的外部连接和操作白名单。
func ListConnections(db *gorm.DB) ([]ConnectionView, error) {
	var connections []model.ExternalConnection
	if err := db.Order("id asc").Find(&connections).Error; err != nil {
		return nil, err
	}
	result := make([]ConnectionView, 0, len(connections))
	for _, connection := range connections {
		view := ConnectionView{ExternalConnection: connection}
		if err := db.Where("connection_id = ?", connection.ID).Order("id asc").Find(&view.Operations).Error; err != nil {
			return nil, err
		}
		result = append(result, view)
	}
	return result, nil
}

// SaveConnection 新建或更新外部连接，凭证仅允许保存在服务端环境变量引用中。
func SaveConnection(db *gorm.DB, uid, connectionID int64, input ConnectionInput) (*ConnectionView, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.BaseURL = strings.TrimSpace(input.BaseURL)
	input.CredentialRef = strings.TrimSpace(input.CredentialRef)
	input.Remark = strings.TrimSpace(input.Remark)
	if input.Name == "" || len([]rune(input.Name)) > 128 {
		return nil, fmt.Errorf("%w：连接名称不能为空且不超过 128 字", ErrValidate)
	}
	parsed, err := url.Parse(input.BaseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("%w：连接地址必须是合法的 http/https 地址", ErrValidate)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("%w：连接地址不允许包含用户信息", ErrValidate)
	}
	hosts := make([]string, 0, len(input.AllowedHosts))
	baseHost := strings.ToLower(parsed.Hostname())
	containsBase := false
	for _, item := range input.AllowedHosts {
		host := strings.ToLower(strings.TrimSpace(item))
		if host == "" {
			continue
		}
		hosts = append(hosts, host)
		if host == baseHost {
			containsBase = true
		}
	}
	if len(hosts) == 0 || !containsBase {
		return nil, fmt.Errorf("%w：批准主机必须包含连接地址的主机", ErrValidate)
	}
	if input.CredentialRef != "" && !strings.HasPrefix(input.CredentialRef, "env:") {
		return nil, fmt.Errorf("%w：凭证引用格式应为 env:变量名", ErrValidate)
	}
	if strings.TrimSpace(input.AuthHeader) == "" {
		input.AuthHeader = "Authorization"
	}
	var saved model.ExternalConnection
	err = db.Transaction(func(tx *gorm.DB) error {
		if connectionID > 0 {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&saved, connectionID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrConnectionNotFound
				}
				return err
			}
			old := saved
			saved.Name = input.Name
			saved.BaseURL = input.BaseURL
			saved.AllowedHosts = hosts
			saved.CredentialRef = input.CredentialRef
			saved.AuthHeader = input.AuthHeader
			saved.Enabled = input.Enabled
			saved.Remark = input.Remark
			saved.UpdateUID = uid
			if err := tx.Model(&model.ExternalConnection{}).Where("id = ?", saved.ID).Updates(map[string]any{
				"name": saved.Name, "base_url": saved.BaseURL, "allowed_hosts": saved.AllowedHosts,
				"credential_ref": saved.CredentialRef, "auth_header": saved.AuthHeader,
				"enabled": saved.Enabled, "remark": saved.Remark, "update_uid": uid, "update_time": time.Now(),
			}).Error; err != nil {
				return err
			}
			if err := auditExternalFieldChanges(tx, saved.TableName(), saved.ID, uid, map[string][2]any{
				"name": {old.Name, saved.Name}, "base_url": {old.BaseURL, saved.BaseURL},
				"allowed_hosts": {old.AllowedHosts, saved.AllowedHosts}, "credential_ref": {old.CredentialRef, saved.CredentialRef},
				"auth_header": {old.AuthHeader, saved.AuthHeader}, "enabled": {old.Enabled, saved.Enabled},
				"remark": {old.Remark, saved.Remark},
			}); err != nil {
				return err
			}
		} else {
			saved = model.ExternalConnection{
				Name: input.Name, BaseURL: input.BaseURL, AllowedHosts: hosts,
				CredentialRef: input.CredentialRef, AuthHeader: input.AuthHeader,
				Enabled: input.Enabled, Remark: input.Remark, CreateUID: uid, UpdateUID: uid,
			}
			if err := tx.Create(&saved).Error; err != nil {
				return err
			}
			if err := auditExternalAddedFields(tx, saved.TableName(), saved.ID, uid, map[string][2]any{
				"name": {"", saved.Name}, "base_url": {"", saved.BaseURL},
				"allowed_hosts": {"", saved.AllowedHosts}, "credential_ref": {"", saved.CredentialRef},
				"auth_header": {"", saved.AuthHeader}, "enabled": {"", saved.Enabled},
				"remark": {"", saved.Remark},
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &ConnectionView{ExternalConnection: saved, Operations: []model.ExternalOperation{}}, nil
}

// SaveOperation 新建或更新某个连接下经批准的操作。
func SaveOperation(db *gorm.DB, uid, connectionID, operationID int64, input OperationInput) (*model.ExternalOperation, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.Method = strings.ToUpper(strings.TrimSpace(input.Method))
	input.Path = strings.TrimSpace(input.Path)
	if input.Name == "" || len([]rune(input.Name)) > 128 {
		return nil, fmt.Errorf("%w：操作名称不能为空且不超过 128 字", ErrValidate)
	}
	switch input.Method {
	case "GET", "POST", "PUT", "PATCH", "DELETE":
	default:
		return nil, fmt.Errorf("%w：操作方法不受支持", ErrValidate)
	}
	if input.Path == "" || !strings.HasPrefix(input.Path, "/") || strings.Contains(input.Path, "://") ||
		strings.Contains(input.Path, "..") || strings.ContainsAny(input.Path, "\r\n") {
		return nil, fmt.Errorf("%w：操作路径必须是以 / 开头的站内路径", ErrValidate)
	}
	if input.TimeoutMs <= 0 || input.TimeoutMs > 60000 {
		return nil, fmt.Errorf("%w：超时时间必须在 1 到 60000 毫秒之间", ErrValidate)
	}
	var saved model.ExternalOperation
	err := db.Transaction(func(tx *gorm.DB) error {
		var connection model.ExternalConnection
		if err := tx.First(&connection, connectionID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrConnectionNotFound
			}
			return err
		}
		if operationID > 0 {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("id = ? AND connection_id = ?", operationID, connectionID).First(&saved).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrOperationNotFound
				}
				return err
			}
			oldOperation := saved
			saved.Name = input.Name
			saved.Method = input.Method
			saved.Path = input.Path
			saved.TimeoutMs = input.TimeoutMs
			saved.Idempotent = input.Idempotent
			if input.SampleResponse != nil {
				saved.SampleResponse = model.JSONObject(input.SampleResponse)
			}
			saved.Enabled = input.Enabled
			saved.UpdateUID = uid
			if err := tx.Model(&model.ExternalOperation{}).Where("id = ?", saved.ID).Updates(map[string]any{
				"name": saved.Name, "method": saved.Method, "path": saved.Path,
				"timeout_ms": saved.TimeoutMs, "idempotent": saved.Idempotent,
				"sample_response": saved.SampleResponse, "enabled": saved.Enabled,
				"update_uid": uid, "update_time": time.Now(),
			}).Error; err != nil {
				return err
			}
			return auditExternalFieldChanges(tx, saved.TableName(), saved.ID, uid, map[string][2]any{
				"name": {oldOperation.Name, saved.Name}, "method": {oldOperation.Method, saved.Method},
				"path": {oldOperation.Path, saved.Path}, "timeout_ms": {oldOperation.TimeoutMs, saved.TimeoutMs},
				"idempotent":      {oldOperation.Idempotent, saved.Idempotent},
				"sample_response": {oldOperation.SampleResponse, saved.SampleResponse},
				"enabled":         {oldOperation.Enabled, saved.Enabled},
			})
		}
		saved = model.ExternalOperation{
			ConnectionID: connectionID, Name: input.Name, Method: input.Method, Path: input.Path,
			TimeoutMs: input.TimeoutMs, Idempotent: input.Idempotent,
			SampleResponse: model.JSONObject(input.SampleResponse), Enabled: input.Enabled,
			CreateUID: uid, UpdateUID: uid,
		}
		if err := tx.Create(&saved).Error; err != nil {
			return err
		}
		return auditExternalAddedFields(tx, saved.TableName(), saved.ID, uid, map[string][2]any{
			"name": {"", saved.Name}, "method": {"", saved.Method}, "path": {"", saved.Path},
			"timeout_ms": {"", saved.TimeoutMs}, "idempotent": {"", saved.Idempotent},
			"sample_response": {"", saved.SampleResponse}, "enabled": {"", saved.Enabled},
		})
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

func auditExternalAddedFields(tx *gorm.DB, table string, id, uid int64, fields map[string][2]any) error {
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		values := fields[key]
		if err := audit.Record(tx, table, id, model.LogEventAdd, key, fmt.Sprint(values[0]), fmt.Sprint(values[1]), uid); err != nil {
			return err
		}
	}
	return nil
}

func auditExternalFieldChanges(tx *gorm.DB, table string, id, uid int64, changes map[string][2]any) error {
	keys := make([]string, 0, len(changes))
	for key := range changes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		values := changes[key]
		oldValue, newValue := fmt.Sprint(values[0]), fmt.Sprint(values[1])
		if oldValue == newValue {
			continue
		}
		if err := audit.Record(tx, table, id, model.LogEventUpdate, key, oldValue, newValue, uid); err != nil {
			return err
		}
	}
	return nil
}
