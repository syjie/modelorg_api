package database

import (
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestBuildDSNUsesExecQueryMode 确保连接串显式关闭 pgx 服务端预编译语句缓存，
// 否则 DDL 后首个数据操作会命中失效 cached plan（SQLSTATE 0A000）。
func TestBuildDSNUsesExecQueryMode(t *testing.T) {
	dsn := buildDSN("127.0.0.1", "5433", "app", "secret", "modelorg")
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if cfg.DefaultQueryExecMode != pgx.QueryExecModeExec {
		t.Fatalf("DefaultQueryExecMode = %v, want %v", cfg.DefaultQueryExecMode, pgx.QueryExecModeExec)
	}
	if cfg.Host != "127.0.0.1" || cfg.Port != 5433 || cfg.User != "app" || cfg.Database != "modelorg" {
		t.Fatalf("连接参数未透传: host=%s port=%d user=%s db=%s", cfg.Host, cfg.Port, cfg.User, cfg.Database)
	}
}
