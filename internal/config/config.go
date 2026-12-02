package config

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds the deployment settings of the service. Search parameters
// (location, radius, window, item limits) are not here: they are dynamic and
// belong to each request or to the code.
type Config struct {
	Port               string
	ServiceName        string
	Env                string
	CORSAllowedOrigins []string

	SefazBaseURL string
	SefazToken   string
	SefazTimeout time.Duration

	DatabaseURL string

	DiscordWebhook       string
	DiscordAlertsWebhook string

	DeepSeekAPIKey  string
	DeepSeekBaseURL string
	DeepSeekModel   string
	DeepSeekTimeout time.Duration

	CheckTimeout time.Duration
}

func Load() (*Config, error) {
	loadEnvFile()

	return &Config{
		Port:               getString("PORT", "8080"),
		ServiceName:        getString("SERVICE_NAME", "back-prices"),
		Env:                os.Getenv("ENV"),
		CORSAllowedOrigins: getList("CORS_ALLOWED_ORIGINS"),

		SefazBaseURL: getString("SEFAZ_BASE_URL", "https://mprs.sefaz.rs.gov.br"),
		SefazToken:   os.Getenv("SEFAZ_TOKEN"),
		SefazTimeout: time.Duration(getInt("SEFAZ_TIMEOUT_SECONDS", 20)) * time.Second,

		DatabaseURL: getString("DATABASE_URL", "postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable"),

		DiscordWebhook:       os.Getenv("DISCORD_WEBHOOK"),
		DiscordAlertsWebhook: os.Getenv("DISCORD_WEBHOOK_ALERTS"),

		DeepSeekAPIKey:  os.Getenv("DEEPSEEK_API_KEY"),
		DeepSeekBaseURL: getString("DEEPSEEK_BASE_URL", "https://api.deepseek.com"),
		DeepSeekModel:   getString("DEEPSEEK_MODEL", "deepseek-chat"),
		DeepSeekTimeout: time.Duration(getInt("DEEPSEEK_TIMEOUT_SECONDS", 30)) * time.Second,

		CheckTimeout: time.Duration(getInt("CHECK_TIMEOUT_SECONDS", 240)) * time.Second,
	}, nil
}

// loadEnvFile copies .env into the process environment without overriding
// variables already set, so the file works for local runs and never wins over
// the real environment.
func loadEnvFile() {
	file, err := os.Open(".env")
	if err != nil {
		return
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if len(line) == 0 || strings.HasPrefix(line, "#") {
			continue
		}

		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			key := strings.TrimSpace(parts[0])
			val := strings.Trim(strings.TrimSpace(parts[1]), "\"")

			if os.Getenv(key) == "" {
				os.Setenv(key, val)
			}
		}
	}
}

func getString(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func getInt(key string, fallback int) int {
	value, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key)))
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func getList(key string) []string {
	raw := os.Getenv(key)
	if raw == "" {
		return nil
	}

	list := make([]string, 0)
	for _, item := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			list = append(list, trimmed)
		}
	}
	return list
}
