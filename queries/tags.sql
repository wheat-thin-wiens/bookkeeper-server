-- name: UpsertTag :one
INSERT INTO tags (name)
VALUES ($1)
ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name
RETURNING *;

-- name: AddBookTag :exec
INSERT INTO book_tags (book_id, tag_id)
VALUES ($1, $2)
ON CONFLICT (book_id, tag_id) DO NOTHING;

-- name: ListBookTags :many
SELECT t.name
FROM tags t
JOIN book_tags bt ON bt.tag_id = t.id
WHERE bt.book_id = $1
ORDER BY t.name ASC;

-- name: ClearBookTags :exec
DELETE FROM book_tags
WHERE book_id = $1;

-- name: ListTags :many
SELECT
    t.id,
    t.name,
    t.created_at,
    COUNT(bt.book_id) AS book_count
FROM tags t
LEFT JOIN book_tags bt ON bt.tag_id = t.id
GROUP BY t.id
ORDER BY t.name ASC;

-- name: GetTagByID :one
SELECT * FROM tags
WHERE id = $1;

-- name: ListBooksByTag :many
SELECT b.*
FROM books b
JOIN book_tags bt ON bt.book_id = b.id
WHERE bt.tag_id = $1
ORDER BY b.sort_title ASC, b.id ASC;
