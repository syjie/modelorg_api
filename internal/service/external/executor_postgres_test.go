package external

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"modelorg-api/internal/model"
)

func openExternalTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_DB_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	return db
}

func TestExternalCallConstraintsAgainstPostgres(t *testing.T) {
	db := openExternalTestDB(t)
	received := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		received <- request.Header.Get("X-Token")
		if request.URL.Path == "/slow" {
			time.Sleep(300 * time.Millisecond)
		}
		if request.URL.Path == "/redirect" {
			http.Redirect(writer, request, "/target", http.StatusFound)
			return
		}
		if request.URL.Path == "/fail" {
			writer.WriteHeader(http.StatusInternalServerError)
			_, _ = writer.Write([]byte("boom"))
			return
		}
		if request.URL.Path == "/huge" {
			_, _ = writer.Write(bytes.Repeat([]byte("x"), MaxResponseBytes+1))
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	t.Setenv("EXTERNAL_TEST_TOKEN", "Bearer test-token")
	rollback := errors.New("rollback external test")
	err = db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		connection := model.ExternalConnection{
			Name: fmt.Sprintf("external_%d", suffix), BaseURL: server.URL,
			AllowedHosts: []string{serverURL.Hostname()}, CredentialRef: "env:EXTERNAL_TEST_TOKEN",
			AuthHeader: "X-Token", Enabled: true,
		}
		if err := tx.Create(&connection).Error; err != nil {
			return err
		}
		success := model.ExternalOperation{ConnectionID: connection.ID, Name: "ok", Method: "POST", Path: "/ok", TimeoutMs: 2000, Enabled: true}
		if err := tx.Create(&success).Error; err != nil {
			return err
		}
		caller := Actor{UID: 1, IsSuper: true}
		status, body, err := Call(context.Background(), tx, caller, connection.ID, success.ID, map[string]any{"a": 1})
		if err != nil || status != 200 || string(body) != `{"ok":true}` {
			return fmt.Errorf("call success: status=%d body=%s err=%v", status, body, err)
		}
		if token := <-received; token != "Bearer test-token" {
			return fmt.Errorf("credential header = %q", token)
		}
		fail := model.ExternalOperation{ConnectionID: connection.ID, Name: "fail", Method: "GET", Path: "/fail", TimeoutMs: 2000, Enabled: true}
		if err := tx.Create(&fail).Error; err != nil {
			return err
		}
		if _, _, err := Call(context.Background(), tx, caller, connection.ID, fail.ID, nil); !errors.Is(err, ErrUncertain) ||
			errors.Is(err, ErrNotSent) {
			return fmt.Errorf("non-2xx response error = %v, want sent and uncertain", err)
		}
		huge := model.ExternalOperation{
			ConnectionID: connection.ID, Name: "huge", Method: "GET",
			Path: "/huge", TimeoutMs: 2000, Idempotent: false, Enabled: true,
		}
		if err := tx.Create(&huge).Error; err != nil {
			return err
		}
		if _, _, err := Call(context.Background(), tx, caller, connection.ID, huge.ID, nil); !errors.Is(err, ErrUncertain) {
			return fmt.Errorf("oversized non-idempotent response error = %v, want ErrUncertain", err)
		}
		redirect := model.ExternalOperation{ConnectionID: connection.ID, Name: "redirect", Method: "GET", Path: "/redirect", TimeoutMs: 2000, Enabled: true}
		if err := tx.Create(&redirect).Error; err != nil {
			return err
		}
		if status, _, err := Call(context.Background(), tx, caller, connection.ID, redirect.ID, nil); err == nil || status != 302 {
			return fmt.Errorf("redirect not blocked: status=%d err=%v", status, err)
		}
		slow := model.ExternalOperation{ConnectionID: connection.ID, Name: "slow", Method: "GET", Path: "/slow", TimeoutMs: 50, Enabled: true}
		if err := tx.Create(&slow).Error; err != nil {
			return err
		}
		if _, _, err := Call(context.Background(), tx, caller, connection.ID, slow.ID, nil); !errors.Is(err, ErrUncertain) {
			return fmt.Errorf("timeout error = %v, want ErrUncertain", err)
		}
		if err := tx.Model(&model.ExternalConnection{}).Where("id = ?", connection.ID).Update("allowed_hosts", `["api.example.com"]`).Error; err != nil {
			return err
		}
		if _, _, err := Call(context.Background(), tx, caller, connection.ID, success.ID, nil); !errors.Is(err, ErrNotSent) {
			return fmt.Errorf("host outside allowlist error = %v, want ErrNotSent", err)
		}
		if _, _, err := Call(context.Background(), tx, Actor{UID: 1}, connection.ID, success.ID, nil); !errors.Is(err, ErrForbidden) ||
			!errors.Is(err, ErrNotSent) {
			return fmt.Errorf("non-admin actor error = %v, want forbidden and not sent", err)
		}
		if err := tx.Model(&model.ExternalConnection{}).Where("id = ?", connection.ID).Updates(map[string]any{
			"allowed_hosts":  fmt.Sprintf(`[%q]`, serverURL.Hostname()),
			"credential_ref": "env:EXTERNAL_TEST_MISSING_TOKEN",
		}).Error; err != nil {
			return err
		}
		if _, _, err := Call(context.Background(), tx, caller, connection.ID, success.ID, nil); !errors.Is(err, ErrNotSent) {
			return fmt.Errorf("missing credential error = %v, want ErrNotSent", err)
		}
		if err := tx.Model(&model.ExternalConnection{}).Where("id = ?", connection.ID).Updates(map[string]any{
			"credential_ref": "env:EXTERNAL_TEST_TOKEN",
			"enabled":        false,
		}).Error; err != nil {
			return err
		}
		if _, _, err := Call(context.Background(), tx, caller, connection.ID, success.ID, nil); !errors.Is(err, ErrNotSent) {
			return fmt.Errorf("disabled connection error = %v, want ErrNotSent", err)
		}
		if err := tx.Model(&model.ExternalConnection{}).Where("id = ?", connection.ID).
			Update("enabled", true).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.ExternalOperation{}).Where("id = ?", success.ID).
			Update("enabled", false).Error; err != nil {
			return err
		}
		if _, _, err := Call(context.Background(), tx, caller, connection.ID, success.ID, nil); !errors.Is(err, ErrNotSent) {
			return fmt.Errorf("disabled operation error = %v, want ErrNotSent", err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("external call test: %v", err)
	}
}
