package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
)

// Config holds runtime configuration loaded from environment variables.
type Config struct {
	Addr              string
	DatabaseURL       string
	LibraryDir        string
	DerivedDir        string
	LogLevel          slog.Level
	AutoMigrate       bool
	CookieSecure      bool
	GoogleBooksAPIKey string
}

// Load reads configuration from environment variables and validates required values.
func Load() (Config, error) {
	cfg := Config{
		Addr:              envOrDefault("BOOKKEEPER_ADDR", ":8080"),
		DatabaseURL:       strings.TrimSpace(os.Getenv("BOOKKEEPER_DATABASE_URL")),
		LibraryDir:        envOrDefault("BOOKKEEPER_LIBRARY_DIR", "./data/library"),
		DerivedDir:        envOrDefault("BOOKKEEPER_DERIVED_DIR", "./data/derived"),
		LogLevel:          slog.LevelInfo,
		AutoMigrate:       true,
		CookieSecure:      false,
		GoogleBooksAPIKey: strings.TrimSpace(os.Getenv("BOOKKEEPER_GOOGLE_BOOKS_API_KEY")),
	}

	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("BOOKKEEPER_DATABASE_URL is required")
	}

	if rawLevel := strings.TrimSpace(os.Getenv("BOOKKEEPER_LOG_LEVEL")); rawLevel != "" {
		level, err := parseLogLevel(rawLevel)
		if err != nil {
			return Config{}, err
		}
		cfg.LogLevel = level
	}

	if rawAutoMigrate := strings.TrimSpace(os.Getenv("BOOKKEEPER_AUTO_MIGRATE")); rawAutoMigrate != "" {
		autoMigrate, err := strconv.ParseBool(rawAutoMigrate)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BOOKKEEPER_AUTO_MIGRATE %q: %w", rawAutoMigrate, err)
		}
		cfg.AutoMigrate = autoMigrate
	}

	if rawCookieSecure := strings.TrimSpace(os.Getenv("BOOKKEEPER_COOKIE_SECURE")); rawCookieSecure != "" {
		cookieSecure, err := strconv.ParseBool(rawCookieSecure)
		if err != nil {
			return Config{}, fmt.Errorf("invalid BOOKKEEPER_COOKIE_SECURE %q: %w", rawCookieSecure, err)
		}
		cfg.CookieSecure = cookieSecure
	}

	return cfg, nil
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func parseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(raw) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid BOOKKEEPER_LOG_LEVEL %q", raw)
	}
}
