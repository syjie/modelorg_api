package main

import (
	"log"
	"os"

	"modelorg-api/internal/database"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func main() {
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		log.Fatal("FLOW_TEST_DB_DSN must point to an isolated test database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		log.Fatalf("open test database: %v", err)
	}
	if err := database.Migrate(db); err != nil {
		log.Fatalf("migrate test database: %v", err)
	}
}
