// Package config loads engram's runtime configuration from environment
// variables. Only variables actually consumed by the current build are
// read here — see docs/memory-wiki-prd.md §11 for the full env var list
// this will grow into as later milestones land.
package config

import (
	"fmt"
	"os"
)

type Config struct {
	HTTPAddr string
	LogLevel string

	DatabaseURL string

	S3Endpoint  string
	S3Bucket    string
	S3AccessKey string
	S3SecretKey string
	S3UseSSL    bool

	LLMProvider string
	LLMAPIKey   string
	LLMModel    string
}

func Load() (Config, error) {
	cfg := Config{
		HTTPAddr:    getEnv("HTTP_ADDR", ":8080"),
		LogLevel:    getEnv("LOG_LEVEL", "info"),
		DatabaseURL: os.Getenv("DATABASE_URL"),
		S3Endpoint:  os.Getenv("S3_ENDPOINT"),
		S3Bucket:    getEnv("S3_BUCKET", "engram-memories"),
		S3AccessKey: os.Getenv("S3_ACCESS_KEY"),
		S3SecretKey: os.Getenv("S3_SECRET_KEY"),
		S3UseSSL:    getEnv("S3_USE_SSL", "false") == "true",
		// Defaults to the stub so a reviewer can run the whole pipeline
		// without an API key (PRD §3).
		LLMProvider: getEnv("LLM_PROVIDER", "stub"),
		LLMAPIKey:   os.Getenv("LLM_API_KEY"),
		// Left empty when unset: the provider owns its own default, so
		// config does not need to import the llm package to know it.
		LLMModel: os.Getenv("LLM_MODEL"),
	}

	var missing []string
	for name, val := range map[string]string{
		"DATABASE_URL":  cfg.DatabaseURL,
		"S3_ENDPOINT":   cfg.S3Endpoint,
		"S3_ACCESS_KEY": cfg.S3AccessKey,
		"S3_SECRET_KEY": cfg.S3SecretKey,
	} {
		if val == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("missing required environment variables: %v", missing)
	}

	return cfg, nil
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
