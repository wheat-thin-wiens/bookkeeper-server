//go:build integration

package testutil

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"bookkeeper-server/migrations"
)

const defaultTestDatabaseURL = "postgres://bookkeeper:bookkeeper@localhost:5433/bookkeeper?sslmode=disable"

// NewTestDB creates an isolated temporary PostgreSQL database, applies all embedded
// migrations, returns a connected pgxpool.Pool, and drops the database on t.Cleanup.
func NewTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()

	baseURL := testDatabaseURL()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	adminConn, err := pgx.Connect(ctx, baseURL)
	if err != nil {
		t.Fatalf("connect to postgres (%s): %v (is docker compose postgres running?)", redactURL(baseURL), err)
	}
	defer func() { _ = adminConn.Close(context.Background()) }()

	dbName := "bookkeeper_test_" + randomHex(t, 6)
	if _, err := adminConn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{dbName}.Sanitize()); err != nil {
		t.Fatalf("create temporary database %s: %v", dbName, err)
	}

	testURL, err := replaceDatabaseName(baseURL, dbName)
	if err != nil {
		t.Fatalf("build test database url: %v", err)
	}

	t.Cleanup(func() {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer dropCancel()

		conn, err := pgx.Connect(dropCtx, baseURL)
		if err != nil {
			t.Logf("warning: failed to connect for dropping %s: %v", dbName, err)
			return
		}
		defer func() { _ = conn.Close(context.Background()) }()

		if _, err := conn.Exec(dropCtx, "DROP DATABASE IF EXISTS "+pgx.Identifier{dbName}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Logf("warning: failed to drop test database %s: %v", dbName, err)
		}
	})

	if err := migrations.Up(testURL); err != nil {
		t.Fatalf("apply migrations to %s: %v", dbName, err)
	}

	pool, err := pgxpool.New(ctx, testURL)
	if err != nil {
		t.Fatalf("create pgxpool for %s: %v", dbName, err)
	}
	t.Cleanup(pool.Close)

	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping %s: %v", dbName, err)
	}

	return pool
}

func testDatabaseURL() string {
	for _, key := range []string{"BOOKKEEPER_TEST_DATABASE_URL", "BOOKKEEPER_DATABASE_URL"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return defaultTestDatabaseURL
}

func replaceDatabaseName(rawURL, dbName string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	u.Path = "/" + dbName
	return u.String(), nil
}

func redactURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "<invalid url>"
	}
	return u.Redacted()
}

func randomHex(t *testing.T, nBytes int) string {
	t.Helper()
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("generate random bytes: %v", err)
	}
	return hex.EncodeToString(b)
}

// StringPtr is a small helper for pointer fields in integration tests.
func StringPtr(s string) *string {
	return &s
}

// FakeSHA256 produces a deterministic 64-char hex string from a seed for tests.
func FakeSHA256(seed string) string {
	h := hex.EncodeToString([]byte(seed))
	if len(h) >= 64 {
		return h[:64]
	}
	return h + strings.Repeat("0", 64-len(h))
}
