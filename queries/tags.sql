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
