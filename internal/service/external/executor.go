package external

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"gorm.io/gorm"

	"modelorg-api/internal/model"
)

// MaxResponseBytes 是外部响应允许读取的最大字节数。
const MaxResponseBytes = 1 << 20

// ErrUncertain 表示外部请求已发出但结果不确定（超时、断连或响应读取失败）。
var ErrUncertain = errors.New("外部请求结果不确定")

// ErrNotSent 表示外部请求在进入发送阶段前已确定失败，目标服务未收到请求。
var ErrNotSent = errors.New("外部请求未发送")

// ErrForbidden 表示当前执行身份无权调用外部连接。
var ErrForbidden = errors.New("当前执行身份无权调用外部连接")

// Actor 是外部调用的受限执行身份。
type Actor struct {
	UID     int64
	IsSuper bool
}

// Call 执行一次经管理员批准的连接操作。
// 请求地址只由连接配置与操作路径决定，表单值或映射值不能改变目标地址。
func Call(ctx context.Context, db *gorm.DB, actor Actor, connectionID, operationID int64, payload map[string]any) (int, []byte, error) {
	return CallWithIdempotencyKey(ctx, db, actor, connectionID, operationID, payload, "")
}

// CallWithIdempotencyKey 执行外部操作，并把调用意图幂等键传给目标服务。
func CallWithIdempotencyKey(
	ctx context.Context,
	db *gorm.DB,
	actor Actor,
	connectionID, operationID int64,
	payload map[string]any,
	idempotencyKey string,
) (int, []byte, error) {
	if !actor.IsSuper {
		return 0, nil, notSent(ErrForbidden)
	}
	return callWithIdempotencyKey(
		ctx, db, actor.UID, connectionID, operationID,
		payload, idempotencyKey,
	)
}

// CallApprovedWithIdempotencyKey 供已通过服务端发布校验的流程节点调用管理员批准的连接操作。
// 凭证仍只从服务端引用解析；调用方必须校验节点配置和运行实例状态。
func CallApprovedWithIdempotencyKey(
	ctx context.Context,
	db *gorm.DB,
	actorUID int64,
	connectionID, operationID int64,
	payload map[string]any,
	idempotencyKey string,
) (int, []byte, error) {
	return callWithIdempotencyKey(
		ctx, db, actorUID, connectionID, operationID,
		payload, idempotencyKey,
	)
}

func callWithIdempotencyKey(
	ctx context.Context,
	db *gorm.DB,
	actorUID int64,
	connectionID, operationID int64,
	payload map[string]any,
	idempotencyKey string,
) (int, []byte, error) {
	if actorUID <= 0 {
		return 0, nil, notSent(ErrForbidden)
	}
	var connection model.ExternalConnection
	if err := db.First(&connection, connectionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil, notSent(errors.New("外部连接不存在"))
		}
		return 0, nil, notSent(err)
	}
	if !connection.Enabled {
		return 0, nil, notSent(errors.New("外部连接未启用"))
	}
	var operation model.ExternalOperation
	if err := db.First(&operation, operationID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil, notSent(errors.New("外部操作不存在"))
		}
		return 0, nil, notSent(err)
	}
	if operation.ConnectionID != connection.ID {
		return 0, nil, notSent(errors.New("外部操作不属于该连接"))
	}
	if !operation.Enabled {
		return 0, nil, notSent(errors.New("外部操作未启用"))
	}
	target, err := resolveTarget(connection, operation)
	if err != nil {
		return 0, nil, notSent(err)
	}
	method := strings.ToUpper(strings.TrimSpace(operation.Method))
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return 0, nil, notSent(errors.New("外部操作的方法不受支持"))
	}
	var body io.Reader
	if method != http.MethodGet && payload != nil {
		encoded, encodeErr := json.Marshal(payload)
		if encodeErr != nil {
			return 0, nil, notSent(errors.New("外部请求数据无法编码"))
		}
		body = bytes.NewReader(encoded)
	}
	timeout := time.Duration(operation.TimeoutMs) * time.Millisecond
	if timeout <= 0 || timeout > time.Minute {
		timeout = 5 * time.Second
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(callCtx, method, target.String(), body)
	if err != nil {
		return 0, nil, notSent(errors.New("外部请求无法创建"))
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Accept", "application/json")
	if key := strings.TrimSpace(idempotencyKey); key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	if reference := strings.TrimSpace(connection.CredentialRef); reference != "" {
		credential, credentialErr := resolveCredential(reference)
		if credentialErr != nil {
			return 0, nil, notSent(credentialErr)
		}
		header := strings.TrimSpace(connection.AuthHeader)
		if header == "" {
			header = "Authorization"
		}
		request.Header.Set(header, credential)
	}
	client := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, fmt.Errorf("%w：%v", ErrUncertain, err)
	}
	defer response.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(response.Body, MaxResponseBytes+1))
	if readErr != nil {
		return response.StatusCode, nil, fmt.Errorf("%w：读取外部响应失败", ErrUncertain)
	}
	if len(raw) > MaxResponseBytes {
		return response.StatusCode, nil, fmt.Errorf("%w：外部响应超出大小限制", ErrUncertain)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		httpErr := fmt.Errorf("外部请求返回 HTTP %d", response.StatusCode)
		if !operation.Idempotent {
			return response.StatusCode, raw, fmt.Errorf("%w：%v", ErrUncertain, httpErr)
		}
		return response.StatusCode, raw, httpErr
	}
	return response.StatusCode, raw, nil
}

func notSent(err error) error {
	return fmt.Errorf("%w：%w", ErrNotSent, err)
}

func resolveTarget(connection model.ExternalConnection, operation model.ExternalOperation) (*url.URL, error) {
	base, err := url.Parse(strings.TrimSpace(connection.BaseURL))
	if err != nil || base.Scheme == "" || base.Host == "" {
		return nil, errors.New("外部连接地址无效")
	}
	if base.Scheme != "http" && base.Scheme != "https" {
		return nil, errors.New("外部连接仅支持 http/https")
	}
	path := strings.TrimSpace(operation.Path)
	if path == "" || strings.Contains(path, "://") || strings.Contains(path, "..") || strings.ContainsAny(path, "\r\n") {
		return nil, errors.New("外部操作路径无效")
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	base.Path = strings.TrimRight(base.Path, "/") + path
	host := strings.ToLower(base.Hostname())
	allowed := false
	for _, item := range connection.AllowedHosts {
		if strings.ToLower(strings.TrimSpace(item)) == host {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, errors.New("外部连接主机不在批准列表内")
	}
	return base, nil
}

func resolveCredential(reference string) (string, error) {
	if !strings.HasPrefix(reference, "env:") {
		return "", errors.New("凭证引用格式不受支持，应为 env:变量名")
	}
	name := strings.TrimSpace(strings.TrimPrefix(reference, "env:"))
	if name == "" {
		return "", errors.New("凭证引用缺少变量名")
	}
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return "", fmt.Errorf("凭证引用 %s 未配置", name)
	}
	return value, nil
}
