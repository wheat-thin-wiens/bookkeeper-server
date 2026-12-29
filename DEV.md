---
title: Bookkeeper Server Development Guide
---

## Dev Environment

### Prerequisites
- Go 1.23+
- Docker & Docker Compose (for local PostgreSQL 16)
- `sqlc` (for regenerating `internal/db` after changing `migrations/` or `queries/`)
- `golangci-lint` (for linting)
- `poppler` (`pdftoppm` and `pdftotext`, optional—used for PDF page-1 cover thumbnails and extracting highlighted quote text from embedded PDF highlights; ingest still works if omitted)

### 1. Start PostgreSQL
`docker-compose.yml` maps host port `5433` (configurable via `POSTGRES_PORT`) to container port `5432` so it doesn't collide with a local Postgres install:

```bash
docker compose up -d postgres
docker compose ps
```

Expected status: `bookkeeper-postgres` should report `Up ... (healthy)`.

### 2. Configure Environment Variables
Copy `.env.example` to `.env` (gitignored) and adjust if needed:

```bash
cp .env.example .env
```

Default local Postgres URL:

```bash
export BOOKKEEPER_DATABASE_URL="postgres://bookkeeper:bookkeeper@localhost:5433/bookkeeper?sslmode=disable"
```

Or load all variables from `.env` into your current shell:

```bash
set -a
source .env
set +a
```

> **Note:** The server intentionally reads only from process environment variables (`os.Getenv`) and does not auto-load `.env` files, keeping behavior identical across local dev, Docker, and `systemd` (`EnvironmentFile=`).

### 3. Run the Server Locally
Embedded SQL migrations run automatically on startup (disable with `BOOKKEEPER_AUTO_MIGRATE=false`):

```bash
BOOKKEEPER_DATABASE_URL="postgres://bookkeeper:bookkeeper@localhost:5433/bookkeeper?sslmode=disable" go run ./cmd/server
```

Expected startup output:

```text
time=2026-12-21T12:00:00.000-06:00 level=INFO msg="applying database migrations"
time=2026-12-21T12:00:00.050-06:00 level=INFO msg="starting bookkeeper server" addr=:8080
```

### 4. Quick Manual Smoke Checks
With the server running on `:8080`:

```bash
# Liveness & Postgres readiness (public)
curl http://localhost:8080/healthz
curl http://localhost:8080/readyz

# First-run admin setup (saves session cookie to cookies.txt)
curl -c /tmp/cookies.txt -X POST http://localhost:8080/api/v1/auth/setup \
  -H "Content-Type: application/json" \
  -d '{"username":"admin","password":"changeme123"}'

# Upload a PDF or EPUB (authenticated via session cookie)
curl -b /tmp/cookies.txt -F "file=@/path/to/book.pdf" http://localhost:8080/api/v1/books

# If a potential metadata duplicate is detected (HTTP 409), confirm by re-uploading with force=true
curl -b /tmp/cookies.txt -F "file=@/path/to/book.pdf" -F "force=true" http://localhost:8080/api/v1/books

# List books
curl -b /tmp/cookies.txt http://localhost:8080/api/v1/books

# Stream the first 100 bytes of a book file (Range + ETag)
curl -b /tmp/cookies.txt -i -H "Range: bytes=0-99" http://localhost:8080/api/v1/books/<book-id>/files/<file-id>
```

### 5. Regenerating `sqlc` Code
Whenever you modify `migrations/*.sql` or `queries/*.sql`, regenerate `internal/db/` (never hand-edit files in `internal/db/`):

```bash
sqlc generate
```

Expected outcome: exits `0` with no output.

---

## Testing

### 1. Unit Tests (no Postgres required)
Run all unit tests across the repo:

```bash
go test -v ./...
```

*(Add `-count=1` to bypass Go's test cache and force every test to re-run.)*

**What is tested:**
- `internal/config`: env var defaults, required `BOOKKEEPER_DATABASE_URL`, overrides, and invalid `BOOKKEEPER_LOG_LEVEL` / `BOOKKEEPER_AUTO_MIGRATE` errors.
- `internal/storage`: immutable content-addressed original path layout (`{sha256[:2]}/{sha256}.{ext}`), non-overwrite guarantee on duplicate hash, derived file overwrite/delete, and path traversal rejection.
- `internal/catalog`: `SortTitle` (stripping leading `"The "`, `"A "`, `"An "`) and `SortAuthorName`.
- `internal/ingest`: EPUB OPF metadata & cover extraction, PDF metadata/page-count (`pdfcpu`) & page-1 cover rendering (`pdftoppm`), SHA-256 deduplication, metadata-based duplicate detection (external search fallback, ISBN/title/author matching, `ForceDuplicate`, `WarnOnlyDuplicates`), and rejecting unsupported formats or empty files.
- `internal/metadata`: Open Library & Google Books provider JSON mapping, concurrent aggregation, and graceful partial-failure warnings.
- `internal/opds`: OPDS 1.2 Atom XML root/navigation/acquisition feeds, pagination links, cover links, and OpenSearch descriptor XML.
- `internal/http`: `/healthz`, `/readyz` (stubbed DB), `/api/v1/books` list/upload/patch/delete, and `Range` (`206`) / `If-None-Match` (`304`) streaming.

**Sample output:**

```text
?   	bookkeeper-server/cmd/server	[no test files]
=== RUN   TestSortTitle
--- PASS: TestSortTitle (0.00s)
=== RUN   TestSortAuthorName
--- PASS: TestSortAuthorName (0.00s)
PASS
ok  	bookkeeper-server/internal/catalog	0.003s
=== RUN   TestLoadDefaults
--- PASS: TestLoadDefaults (0.00s)
...
PASS
ok  	bookkeeper-server/internal/config	0.002s
?   	bookkeeper-server/internal/db	[no test files]
=== RUN   TestBookEndpointsAndRangeStreaming
...
PASS
ok  	bookkeeper-server/internal/http	0.005s
=== RUN   TestIngestEPUBAndDedup
--- PASS: TestIngestEPUBAndDedup (0.00s)
=== RUN   TestIngestValidationErrors
--- PASS: TestIngestValidationErrors (0.00s)
PASS
ok  	bookkeeper-server/internal/ingest	0.004s
=== RUN   TestLocalStorePutAndOpenOriginal
--- PASS: TestLocalStorePutAndOpenOriginal (0.00s)
=== RUN   TestLocalStoreDerived
--- PASS: TestLocalStoreDerived (0.00s)
=== RUN   TestLocalStoreRejectsTraversal
--- PASS: TestLocalStoreRejectsTraversal (0.00s)
PASS
ok  	bookkeeper-server/internal/storage	0.002s
?   	bookkeeper-server/migrations	[no test files]
```

**Expected outcome:** Exit code `0`, completes in `< 1s`, `PASS` for `catalog`, `config`, `http`, `ingest`, and `storage`.

---

### 2. Postgres-Backed Integration Tests
Ensure the Postgres container is running first (`docker compose up -d postgres`), then run:

```bash
go test -v -tags=integration ./...
```

Integration tests use `internal/testutil.NewTestDB(t)`, which creates a fresh temporary database (`bookkeeper_test_<rand>`), applies all embedded migrations, runs the test, and drops the temporary database on cleanup. Your dev `bookkeeper` database is never modified.

To point integration tests at a non-default Postgres instance:

```bash
BOOKKEEPER_TEST_DATABASE_URL="postgres://bookkeeper:bookkeeper@localhost:5433/bookkeeper?sslmode=disable" \
  go test -v -tags=integration ./...
```

**What is tested (in addition to all unit tests):**
- `internal/auth` (`TestAuthServiceFlow`): initial admin setup (`SetupAdmin` + `ErrSetupComplete`), session login/logout/verification, case-insensitive username uniqueness, personal API/OPDS token creation/revocation, and Bearer + HTTP Basic authentication.
- `internal/catalog` (`TestCatalogServiceCRUD`, `TestCatalogAuthorsTagsSeriesAndShelves`): real Postgres transactions & queries for books CRUD, authors/tags browsing, series CRUD + `series_index` ordering, and per-user shelves with cross-user isolation.
- `internal/reading` (`TestReadingServiceAndUserIsolation`): per-user reading progress upsert/listing, bookmarks, annotations CRUD, and cross-user isolation checks.
- `internal/search` (`TestSearchServiceFTS`): PostgreSQL `tsvector` full-text search across titles, authors, ISBNs, phrases, weighted relevance ranking, and live trigger refresh on metadata edits.
- `internal/jobs` (`TestWorkerEnqueueDedupeRunAndFail`): Postgres `FOR UPDATE SKIP LOCKED` job claiming, active `dedupe_key` deduplication, retry scheduling, and permanent failure on `max_attempts`.
- `internal/http` (`TestEndToEndBooksAPI`): full stack with real Postgres, `LocalStore`, `auth.Service`, `catalog.Service`, `ingest.Service`, and Gin router—covering `/readyz`, `401` on unauthenticated `/api/v1/books`, `/api/v1/auth/setup` session cookie, Bearer API token auth, EPUB + PDF upload & cover rendering, SHA-256 duplicate detection (`200` with `duplicate: true`), listing, `Range` (`206`) & `If-None-Match` (`304`) file streaming, `PATCH` metadata edits, and `DELETE`.

**Sample output:**

```text
=== RUN   TestCatalogServiceCRUD
--- PASS: TestCatalogServiceCRUD (0.38s)
PASS
ok  	bookkeeper-server/internal/catalog	0.386s
...
=== RUN   TestEndToEndBooksAPI
--- PASS: TestEndToEndBooksAPI (0.24s)
PASS
ok  	bookkeeper-server/internal/http	0.244s
```

**Expected outcome:** Exit code `0`, completes in ~`0.5–1.0s`, with `TestCatalogServiceCRUD` and `TestEndToEndBooksAPI` both reporting `PASS`. If Postgres is not running, tests fail immediately with `connect to postgres (...): ... (is docker compose postgres running?)`.

---

### 3. Running a Single Test
Use `-run <Regex>` with the package path:

```bash
go test -v -tags=integration -run TestEndToEndBooksAPI ./internal/http
```

---

### 4. Linting
Run `golangci-lint` against both regular and integration-tagged builds:

```bash
golangci-lint run
golangci-lint run --build-tags=integration
```

**Sample & expected output:**

```text
0 issues.
```
