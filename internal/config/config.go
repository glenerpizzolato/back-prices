package config

import (
	"bufio"
	"os"
	"strings"
)

// Config holds the deployment settings of the service. Search parameters
// (location, radius, window, item limits) are not here: they are dynamic and
// belong to each request or to the code.
type Config struct {
	Port        string
	ServiceName string
	Env         string

	SefazBaseURL string
	SefazToken   string

	DatabaseURL string

	DiscordWebhook       string
	DiscordAlertsWebhook string

	DeepSeekAPIKey  string
	DeepSeekBaseURL string
}

func Load() (*Config, error) {
	loadEnvFile()

	return &Config{
		Port:        getString("PORT", "8080"),
		ServiceName: getString("SERVICE_NAME", "back-prices"),
		Env:         os.Getenv("ENV"),

		SefazBaseURL: getString("SEFAZ_BASE_URL", "https://mprs.sefaz.rs.gov.br"),
		SefazToken:   os.Getenv("SEFAZ_TOKEN"),

		DatabaseURL: getString("DATABASE_URL", "postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable"),

		DiscordWebhook:       os.Getenv("DISCORD_WEBHOOK"),
		DiscordAlertsWebhook: os.Getenv("DISCORD_WEBHOOK_ALERTS"),

		DeepSeekAPIKey:  os.Getenv("DEEPSEEK_API_KEY"),
		DeepSeekBaseURL: getString("DEEPSEEK_BASE_URL", "https://api.deepseek.com"),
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
