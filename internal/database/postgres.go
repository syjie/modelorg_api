package database

import (
	"fmt"

	"modelorg-api/internal/config"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// New 建立 PG 连接；业务连接使用普通账号（发布 DDL 走独立账号，见 migrate.go）。
func New(cfg *config.Config) (*gorm.DB, error) {
	dsn := fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=disable TimeZone=Asia/Shanghai",
		cfg.DBHost, cfg.DBPort, cfg.DBUser, cfg.DBPassword, cfg.DBName,
	)
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Warn),
		NamingStrategy: schema.NamingStrategy{
			TablePrefix:   "ya_",
			SingularTable: true,
		},
	})
	if err != nil {
		return nil, err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(50)
	sqlDB.SetMaxIdleConns(10)
	return db, nil
}

// NewDDL 建立独立 DDL 发布连接（表结构变更走特权账号，与业务连接分离）。
// 未配置 DDL_DB_USER 时返回 nil，调用方回退到业务连接（仅限开发态）。
func NewDDL(cfg *config.Config) (*gorm.DB, error) {
	if cfg.DDLDBUser == "" {
		return nil, nil
	}
	sub := &config.Config{
		DBHost:     firstNonEmpty(cfg.DDLDBHost, cfg.DBHost),
		DBPort:     firstNonEmpty(cfg.DDLDBPort, cfg.DBPort),
		DBUser:     cfg.DDLDBUser,
		DBPassword: cfg.DDLDBPassword,
		DBName:     firstNonEmpty(cfg.DDLDBName, cfg.DBName),
	}
	return New(sub)
}

func firstNonEmpty(v, def string) string {
	if v != "" {
		return v
	}
	return def
}
