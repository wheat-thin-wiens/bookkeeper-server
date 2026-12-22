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
    started_at = COALESCE(reading_progress.started_at, EXCLUDED.started_at),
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
INSERT INTO annotations (user_id, book_id, location, page, quote, note, color)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: ListAnnotations :many
SELECT * FROM annotations
WHERE user_id = $1 AND book_id = $2
ORDER BY created_at DESC;

-- name: UpdateAnnotation :one
UPDATE annotations
SET
    quote = $4,
    note = $5,
    color = $6,
    updated_at = now()
WHERE id = $1 AND user_id = $2 AND book_id = $3
RETURNING *;

-- name: GetAnnotation :one
SELECT * FROM annotations
WHERE id = $1 AND user_id = $2 AND book_id = $3;

-- name: DeleteAnnotation :execrows
DELETE FROM annotations
WHERE id = $1 AND user_id = $2 AND book_id = $3;
