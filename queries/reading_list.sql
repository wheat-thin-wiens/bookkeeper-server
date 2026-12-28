-- name: ListReadingList :many
SELECT user_id, book_id, position, added_at
FROM reading_list
WHERE user_id = $1
ORDER BY position ASC, added_at ASC;

-- name: AddToReadingList :one
INSERT INTO reading_list (user_id, book_id, position)
VALUES (
    $1,
    $2,
    COALESCE((SELECT MAX(rl.position) + 1 FROM reading_list rl WHERE rl.user_id = $1), 0)
)
ON CONFLICT (user_id, book_id) DO UPDATE SET
    position = reading_list.position
RETURNING *;

-- name: UpdateReadingListPosition :exec
UPDATE reading_list
SET position = $3
WHERE user_id = $1 AND book_id = $2;

-- name: RemoveFromReadingList :execrows
DELETE FROM reading_list
WHERE user_id = $1 AND book_id = $2;
