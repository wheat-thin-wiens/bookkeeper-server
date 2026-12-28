-- name: CreateBookFile :one
INSERT INTO book_files (
    book_id,
    sha256,
    format,
    mime_type,
    size_bytes,
    original_filename,
    storage_key,
    page_count
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8
)
RETURNING *;

-- name: GetBookFileByID :one
SELECT * FROM book_files
WHERE id = $1 AND book_id = $2;

-- name: GetBookFileBySHA256 :one
SELECT * FROM book_files
WHERE sha256 = $1;

-- name: ListBookFiles :many
SELECT * FROM book_files
WHERE book_id = $1
ORDER BY created_at ASC;

-- name: UpdateBookFileStorage :one
UPDATE book_files
SET sha256 = $3,
    size_bytes = $4,
    storage_key = $5
WHERE id = $1 AND book_id = $2
RETURNING *;
