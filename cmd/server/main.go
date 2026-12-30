package main

import (
	"log"
	"time"

	"modelorg-api/internal/config"
	"modelorg-api/internal/database"
	"modelorg-api/internal/router"
	"modelorg-api/internal/service/automation"
	"modelorg-api/internal/service/system"
	"modelorg-api/internal/service/workflow"

	"github.com/joho/godotenv"
)

func main() {
	// 本地开发可加载 .env；生产由部署环境注入，缺失不报错
	_ = godotenv.Load()

	cfg := config.Load()

	db, err := database.New(cfg)
	if err != nil {
		log.Fatalf("connect database: %v", err)
	}
	ddlDB, err := database.NewDDL(cfg)
	if err != nil {
		log.Fatalf("connect ddl database: %v", err)
	}
	if err := database.Migrate(db); err != nil {
		log.Fatalf("run migrations: %v", err)
	}
	if err := system.EnsureSuperAdmin(db, cfg); err != nil {
		log.Fatalf("seed super admin: %v", err)
	}
	workflow.StartBackground(db, time.Duration(cfg.WorkerInterval)*time.Second)
	automation.StartBackground(db, time.Duration(cfg.WorkerInterval)*time.Second)

	r := router.New(cfg, db, ddlDB)
	if err := r.Run(":" + cfg.AppPort); err != nil {
		log.Fatalf("start server: %v", err)
	}
}
