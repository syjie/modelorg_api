package config

import (
	"os"
	"strconv"
)

// Config 应用配置，全部来自环境变量（缺省值只用于本地开发）。
type Config struct {
	AppPort        string
	DBHost         string
	DBPort         string
	DBUser         string
	DBPassword     string
	DBName         string
	DDLDBHost      string
	DDLDBPort      string
	DDLDBUser      string
	DDLDBPassword  string
	DDLDBName      string
	JWTSecret      string
	TokenTTL       int
	AdminUser      string
	AdminPass      string
	AttachmentDir  string
	WorkerInterval int

	TranslationURL      string
	TranslationProvider string
	TranslationAPIKey   string
}

// Load 从环境变量读取配置。
func Load() *Config {
	return &Config{
		AppPort:        getEnv("APP_PORT", "8080"),
		DBHost:         getEnv("DB_HOST", "127.0.0.1"),
		DBPort:         getEnv("DB_PORT", "5432"),
		DBUser:         getEnv("DB_USER", "modelorg"),
		DBPassword:     getEnv("DB_PASSWORD", "modelorg"),
		DBName:         getEnv("DB_NAME", "modelorg"),
		DDLDBHost:      getEnv("DDL_DB_HOST", ""),
		DDLDBPort:      getEnv("DDL_DB_PORT", ""),
		DDLDBUser:      getEnv("DDL_DB_USER", ""),
		DDLDBPassword:  getEnv("DDL_DB_PASSWORD", ""),
		DDLDBName:      getEnv("DDL_DB_NAME", ""),
		JWTSecret:      getEnv("JWT_SECRET", "dev-secret-change-me"),
		TokenTTL:       getEnvInt("TOKEN_TTL", 7200),
		AdminUser:      getEnv("ADMIN_USERNAME", "admin"),
		AdminPass:      getEnv("ADMIN_PASSWORD", "admin123"),
		AttachmentDir:  getEnv("ATTACHMENT_DIR", "./uploads"),
		WorkerInterval: getEnvPositiveInt("WORKER_INTERVAL_SECONDS", 60),

		TranslationURL:      getEnv("TRANSLATION_URL", "https://api.mymemory.translated.net/get"),
		TranslationProvider: getEnv("TRANSLATION_PROVIDER", "mymemory"),
		TranslationAPIKey:   os.Getenv("TRANSLATION_API_KEY"),
	}
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getEnvInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func getEnvPositiveInt(key string, def int) int {
	v := getEnvInt(key, def)
	if v <= 0 {
		return def
	}
	return v
}
