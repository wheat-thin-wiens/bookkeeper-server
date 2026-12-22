---
name: bookkeeper-server
description: backend server for bookkeeper book server
---

## Stack
- Go 1.23+, Gin (`github.com/gin-gonic/gin`)
- PostgreSQL 16+ via `pgx/v5`
- `sqlc` for typed SQL queries (no ORM / no GORM)
- `golang-migrate` for schema migrations
- `fsnotify` for BookDrop folder watching
- OpenAPI 3.1 (`api/openapi.yaml`) is the API contract consumed by `bookkeeper-web`

## Target Platforms
- Arch Linux via `systemd` service
- Proxmox LXC via `docker compose`

## Layout
- `cmd/server/` — entrypoint, config loading, wiring, graceful shutdown
- `internal/http/` — Gin router, middleware, REST handlers (thin: parse, call service, serialize)
- `internal/opds/` — OPDS 1.2 Atom XML feeds + acquisition links
- `internal/catalog/` — books, authors, series, tags, shelves
- `internal/ingest/` — drop-folder watcher, upload handling, sha256 dedup, EPUB/PDF metadata & cover extraction
- `internal/metadata/` — external providers (Open Library, Google Books) behind a common interface
- `internal/reading/` — reading progress, bookmarks, annotations
- `internal/search/` — PostgreSQL `tsvector` FTS queries
- `internal/storage/` — `Store` interface (local FS implementation first, S3-compatible later)
- `internal/auth/` — users, sessions/JWT for SPA, HTTP Basic / token auth for OPDS
- `internal/jobs/` — Postgres `FOR UPDATE SKIP LOCKED` worker loop
- `internal/db/` — `sqlc` generated code (do not hand-edit)
- `migrations/` — numbered SQL up/down migrations
- `queries/` — `.sql` files for `sqlc`
- `api/openapi.yaml` — public REST contract

## Commands
- `go test ./...` — unit tests
- `go test -tags=integration ./...` — Postgres-backed integration tests
- `sqlc generate` — regenerate `internal/db` after changing `migrations/` or `queries/`
- `golangci-lint run` — lint
- `go run ./cmd/server` — run locally

## Hard Rules
- **Never mutate original book files.** Originals are content-addressed (`/library/{sha256[:2]}/{sha256}.{ext}`) and immutable. Covers and converted files go in the derived directory and must be safely regenerable.
- **No business logic in Gin handlers.** Handlers validate input, call domain packages, and map errors to HTTP status codes.
- **No cross-package DB access.** Domain packages talk to Postgres through `internal/db` queries scoped to their domain; cross-domain coordination goes through service interfaces.
- **Keep `api/openapi.yaml` in sync.** Any change to `/api/v1` request/response shapes must update `api/openapi.yaml` in the same commit.
- **External metadata never auto-overwrites.** Provider lookups return suggestions; user edits are authoritative.
- **Files are served with `Range` and `ETag` support** so in-browser readers and e-readers can stream/cache cleanly.

## Verification

## Other Rules
- In this repo there is a file called DEV.md, and it should include the following:
  - Detailed examples of tests to run, including commands to run tests, sample output and expected output
  - Instructions on how to spin up test environment, for example BOOKKEEPER_DATABASE_URL=$BOOKKEEPER_DATABASE_URL, docker compose up -d postgres, etc.
