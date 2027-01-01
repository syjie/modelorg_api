package config

import (
	"os"
	"strconv"
	"strings"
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
	// TranslationFallbacks 为逗号分隔的备用服务配置，off 表示禁用。
	TranslationFallbacks string
	// TranslationAzureKey 为 Azure Translator 免费额度资源的密钥。
	TranslationAzureKey string
	// TranslationAzureRegion 为 Azure Translator 区域资源的区域。
	TranslationAzureRegion string
	// TranslationDeepLKey 为 DeepL 免费 API 的密钥。
	TranslationDeepLKey string
}

// Load 从环境变量读取配置。
func Load() *Config {
	translationProvider, translationURL, translationFallbacks := loadTranslationSources()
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

		TranslationURL:         translationURL,
		TranslationProvider:    translationProvider,
		TranslationAPIKey:      os.Getenv("TRANSLATION_API_KEY"),
		TranslationFallbacks:   getEnv("TRANSLATION_FALLBACKS", translationFallbacks),
		TranslationAzureKey:    os.Getenv("TRANSLATION_AZURE_API_KEY"),
		TranslationAzureRegion: os.Getenv("TRANSLATION_AZURE_REGION"),
		TranslationDeepLKey:    os.Getenv("TRANSLATION_DEEPL_API_KEY"),
	}
}

func loadTranslationSources() (string, string, string) {
	const (
		indexURL  = "https://index-translate.bilibili.com/v1/chat/completions"
		xiaoURL   = "https://xiaoapi.cn/v1/zs_fanyi.php"
		memoryURL = "https://api.mymemory.translated.net/get"
	)
	publicSources := []struct {
		provider string
		address  string
	}{
		{"index-translate", indexURL},
		{"xiaoapi-qqfy", xiaoURL},
		{"xiaoapi-youdao", xiaoURL},
		{"mymemory", memoryURL},
	}
	defaultProvider := "index-translate"
	configuredURL := os.Getenv("TRANSLATION_URL")
	if (configuredURL != "" && configuredURL != indexURL) || (configuredURL == "" && os.Getenv("TRANSLATION_API_KEY") != "") {
		// 兼容旧版本只配置 TRANSLATION_URL 时使用 MyMemory 的行为。
		defaultProvider = "mymemory"
	}
	provider := getEnv("TRANSLATION_PROVIDER", defaultProvider)
	defaultURL := memoryURL
	for _, source := range publicSources {
		if source.provider == provider {
			defaultURL = source.address
			break
		}
	}
	address := getEnv("TRANSLATION_URL", defaultURL)
	// 已知公开首选接口自动加入其他公开接口，自建服务可显式指定备用地址。
	var fallbacks []string
	publicPrimary := false
	for _, source := range publicSources {
		if source.provider == provider && source.address == address {
			publicPrimary = true
			continue
		}
		fallbacks = append(fallbacks, source.provider+"="+source.address)
	}
	if !publicPrimary {
		return provider, address, ""
	}
	return provider, address, strings.Join(fallbacks, ",")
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
