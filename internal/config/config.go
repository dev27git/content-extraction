package config

import (
	"os"
	"strconv"
	"time"
)

const (
	defaultMaxFileBytes = 100 * 1024 * 1024
	defaultSLO          = 600 * time.Millisecond
	defaultTikaTimeout  = 120 * time.Second
)

type Config struct {
	Addr                string
	TikaURL             string
	TikaFallbackEnabled bool
	TikaTimeout         time.Duration
	OCREnabled          bool
	OCRCommand          string
	OCRTimeout          time.Duration
	MaxFileBytes        int64
	SLO                 time.Duration
	ServiceName         string
}

func FromEnv() Config {
	return Config{
		Addr:                envString("ADDR", ":8080"),
		TikaURL:             envString("TIKA_URL", "http://127.0.0.1:9998"),
		TikaFallbackEnabled: envBool("TIKA_FALLBACK_ENABLED", true),
		TikaTimeout:         time.Duration(envInt64("TIKA_TIMEOUT_MS", int64(defaultTikaTimeout/time.Millisecond))) * time.Millisecond,
		OCREnabled:          envBool("OCR_ENABLED", true),
		OCRCommand:          envString("OCR_COMMAND", "tesseract"),
		OCRTimeout:          time.Duration(envInt64("OCR_TIMEOUT_MS", 5000)) * time.Millisecond,
		MaxFileBytes:        envInt64("MAX_FILE_BYTES", defaultMaxFileBytes),
		SLO:                 time.Duration(envInt64("SLO_MS", int64(defaultSLO/time.Millisecond))) * time.Millisecond,
		ServiceName:         envString("SERVICE_NAME", "dlp-content-extraction-service"),
	}
}

func envString(key, fallback string) string {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	return value
}

func envInt64(key string, fallback int64) int64 {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func envBool(key string, fallback bool) bool {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	switch value {
	case "1", "true", "TRUE", "True", "yes", "YES", "on", "ON":
		return true
	case "0", "false", "FALSE", "False", "no", "NO", "off", "OFF":
		return false
	default:
		return fallback
	}
}
