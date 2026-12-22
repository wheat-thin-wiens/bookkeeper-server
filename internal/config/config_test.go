package config

import (
	"log/slog"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("BOOKKEEPER_DATABASE_URL", "postgres://bookkeeper:bookkeeper@localhost:5432/bookkeeper?sslmode=disable")
	t.Setenv("BOOKKEEPER_ADDR", "")
	t.Setenv("BOOKKEEPER_LIBRARY_DIR", "")
	t.Setenv("BOOKKEEPER_DERIVED_DIR", "")
	t.Setenv("BOOKKEEPER_BOOKDROP_DIR", "")
	t.Setenv("BOOKKEEPER_LOG_LEVEL", "")
	t.Setenv("BOOKKEEPER_AUTO_MIGRATE", "")
	t.Setenv("BOOKKEEPER_COOKIE_SECURE", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	if cfg.Addr != ":8080" {
		t.Errorf("Addr = %q, want %q", cfg.Addr, ":8080")
	}
	if cfg.LibraryDir != "./data/library" {
		t.Errorf("LibraryDir = %q, want %q", cfg.LibraryDir, "./data/library")
	}
	if cfg.DerivedDir != "./data/derived" {
		t.Errorf("DerivedDir = %q, want %q", cfg.DerivedDir, "./data/derived")
	}
	if cfg.BookDropDir != "./data/bookdrop" {
		t.Errorf("BookDropDir = %q, want %q", cfg.BookDropDir, "./data/bookdrop")
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want %v", cfg.LogLevel, slog.LevelInfo)
	}
	if !cfg.AutoMigrate {
		t.Errorf("AutoMigrate = false, want true")
	}
	if cfg.CookieSecure {
		t.Errorf("CookieSecure = true, want false")
	}
}

func TestLoadRequiresDatabaseURL(t *testing.T) {
	t.Setenv("BOOKKEEPER_DATABASE_URL", "")

	if _, err := Load(); err == nil {
		t.Fatal("Load() expected error when BOOKKEEPER_DATABASE_URL is empty, got nil")
	}
}

func TestLoadOverrides(t *testing.T) {
	t.Setenv("BOOKKEEPER_DATABASE_URL", "postgres://user:pass@db:5432/books")
	t.Setenv("BOOKKEEPER_ADDR", "127.0.0.1:9090")
	t.Setenv("BOOKKEEPER_LOG_LEVEL", "debug")
	t.Setenv("BOOKKEEPER_AUTO_MIGRATE", "false")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	if cfg.Addr != "127.0.0.1:9090" {
		t.Errorf("Addr = %q, want %q", cfg.Addr, "127.0.0.1:9090")
	}
	if cfg.LogLevel != slog.LevelDebug {
		t.Errorf("LogLevel = %v, want %v", cfg.LogLevel, slog.LevelDebug)
	}
	if cfg.AutoMigrate {
		t.Errorf("AutoMigrate = true, want false")
	}
}

func TestLoadInvalidValues(t *testing.T) {
	t.Run("invalid log level", func(t *testing.T) {
		t.Setenv("BOOKKEEPER_DATABASE_URL", "postgres://user:pass@db:5432/books")
		t.Setenv("BOOKKEEPER_LOG_LEVEL", "verbose")

		if _, err := Load(); err == nil {
			t.Fatal("expected error for invalid log level, got nil")
		}
	})

	t.Run("invalid auto migrate", func(t *testing.T) {
		t.Setenv("BOOKKEEPER_DATABASE_URL", "postgres://user:pass@db:5432/books")
		t.Setenv("BOOKKEEPER_LOG_LEVEL", "info")
		t.Setenv("BOOKKEEPER_AUTO_MIGRATE", "maybe")

		if _, err := Load(); err == nil {
			t.Fatal("expected error for invalid auto migrate, got nil")
		}
	})
}
