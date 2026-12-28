-- name: UpsertReadingProgress :one
INSERT INTO reading_progress (
    user_id,
    book_id,
    location,
    page,
    progress,
    status,
    started_at,
    finished_at,
    updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, now()
)
ON CONFLICT (user_id, book_id) DO UPDATE SET
    location = EXCLUDED.location,
    page = EXCLUDED.page,
    progress = EXCLUDED.progress,
    status = EXCLUDED.status,
    started_at = CASE
        WHEN EXCLUDED.status = 'unread' THEN NULL
        ELSE COALESCE(reading_progress.started_at, EXCLUDED.started_at)
    END,
    finished_at = CASE
        WHEN EXCLUDED.status = 'finished' THEN COALESCE(reading_progress.finished_at, EXCLUDED.finished_at, now())
        ELSE NULL
    END,
    updated_at = now()
RETURNING *;

-- name: GetReadingProgress :one
SELECT * FROM reading_progress
WHERE user_id = $1 AND book_id = $2;

-- name: ListUserReadingProgress :many
SELECT * FROM reading_progress
WHERE user_id = $1
ORDER BY updated_at DESC
LIMIT $2 OFFSET $3;

-- name: CreateBookmark :one
INSERT INTO bookmarks (user_id, book_id, location, page, label)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: ListBookmarks :many
SELECT * FROM bookmarks
WHERE user_id = $1 AND book_id = $2
ORDER BY created_at DESC;

-- name: DeleteBookmark :execrows
DELETE FROM bookmarks
WHERE id = $1 AND user_id = $2 AND book_id = $3;

-- name: CreateAnnotation :one
INSERT INTO annotations (user_id, book_id, location, page, quote, note, color, position, source, external_ref)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING *;

-- name: ImportAnnotation :one
INSERT INTO annotations (user_id, book_id, location, page, quote, note, color, position, source, external_ref)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'pdf_import', $9)
ON CONFLICT (user_id, book_id, external_ref) WHERE external_ref IS NOT NULL
DO UPDATE SET
    quote = COALESCE(annotations.quote, EXCLUDED.quote),
    updated_at = CASE
        WHEN annotations.quote IS NULL AND EXCLUDED.quote IS NOT NULL THEN now()
        ELSE annotations.updated_at
    END
RETURNING *;

-- name: ListAnnotations :many
SELECT * FROM annotations
WHERE user_id = $1 AND book_id = $2
ORDER BY page ASC NULLS LAST, created_at DESC;

-- name: UpdateAnnotation :one
UPDATE annotations
SET
    quote = $4,
    note = $5,
    color = $6,
    position = $7,
    updated_at = now()
WHERE id = $1 AND user_id = $2 AND book_id = $3
RETURNING *;

-- name: GetAnnotation :one
SELECT * FROM annotations
WHERE id = $1 AND user_id = $2 AND book_id = $3;

-- name: DeleteAnnotation :execrows
DELETE FROM annotations
WHERE id = $1 AND user_id = $2 AND book_id = $3;

-- name: DeleteAllBookAnnotations :execrows
DELETE FROM annotations
WHERE user_id = $1 AND book_id = $2;

-- name: HasAnnotationImport :one
SELECT EXISTS (
    SELECT 1 FROM annotation_imports
    WHERE user_id = $1 AND book_id = $2 AND file_sha256 = $3
);

-- name: RecordAnnotationImport :exec
INSERT INTO annotation_imports (user_id, book_id, file_sha256, imported_count, imported_at)
VALUES ($1, $2, $3, $4, now())
ON CONFLICT (user_id, book_id, file_sha256) DO UPDATE SET
    imported_count = EXCLUDED.imported_count,
    imported_at = now();
