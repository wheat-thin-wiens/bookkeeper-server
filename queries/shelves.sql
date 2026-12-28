-- name: ListUserShelves :many
SELECT
    s.id,
    s.user_id,
    s.name,
    s.description,
    s.created_at,
    s.updated_at,
    COUNT(sb.book_id) AS book_count
FROM shelves s
LEFT JOIN shelf_books sb ON sb.shelf_id = s.id
WHERE s.user_id = $1
GROUP BY s.id
ORDER BY lower(s.name) ASC, s.id ASC;

-- name: GetUserShelfByID :one
SELECT * FROM shelves
WHERE id = $1 AND user_id = $2;

-- name: CreateShelf :one
INSERT INTO shelves (user_id, name, description)
VALUES ($1, $2, $3)
RETURNING *;

-- name: UpdateShelf :one
UPDATE shelves
SET name = $3, description = $4, updated_at = now()
WHERE id = $1 AND user_id = $2
RETURNING *;

-- name: DeleteShelf :execrows
DELETE FROM shelves
WHERE id = $1 AND user_id = $2;

-- name: AddBookToShelf :exec
INSERT INTO shelf_books (shelf_id, book_id, position)
VALUES ($1, $2, $3)
ON CONFLICT (shelf_id, book_id) DO NOTHING;

-- name: RemoveBookFromShelf :execrows
DELETE FROM shelf_books
WHERE shelf_id = $1 AND book_id = $2;

-- name: ListBooksInShelf :many
SELECT b.*
FROM books b
JOIN shelf_books sb ON sb.book_id = b.id
WHERE sb.shelf_id = $1
ORDER BY sb.position ASC, sb.added_at DESC, b.sort_title ASC;

-- name: ListBookShelvesForUser :many
SELECT
    s.id,
    s.user_id,
    s.name,
    s.description,
    s.created_at,
    s.updated_at,
    (SELECT COUNT(*) FROM shelf_books sb2 WHERE sb2.shelf_id = s.id) AS book_count
FROM shelves s
JOIN shelf_books sb ON sb.shelf_id = s.id
WHERE s.user_id = $1 AND sb.book_id = $2
ORDER BY lower(s.name) ASC, s.id ASC;
