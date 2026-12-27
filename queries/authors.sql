-- name: FindAuthorByName :one
SELECT * FROM authors
WHERE lower(name) = lower($1)
LIMIT 1;

-- name: CreateAuthor :one
INSERT INTO authors (name, sort_name)
VALUES ($1, $2)
RETURNING *;

-- name: AddBookAuthor :exec
INSERT INTO book_authors (book_id, author_id, role, position)
VALUES ($1, $2, $3, $4)
ON CONFLICT (book_id, author_id, role) DO NOTHING;

-- name: ListBookAuthors :many
SELECT a.id, a.name, a.sort_name, ba.role, ba.position
FROM authors a
JOIN book_authors ba ON ba.author_id = a.id
WHERE ba.book_id = $1
ORDER BY ba.position ASC, a.sort_name ASC;

-- name: ClearBookAuthors :exec
DELETE FROM book_authors
WHERE book_id = $1;

-- name: ListAuthors :many
SELECT
    a.id,
    a.name,
    a.sort_name,
    a.created_at,
    COUNT(DISTINCT ba.book_id) AS book_count
FROM authors a
LEFT JOIN book_authors ba ON ba.author_id = a.id
GROUP BY a.id
ORDER BY a.sort_name ASC, a.id ASC;

-- name: GetAuthorByID :one
SELECT * FROM authors
WHERE id = $1;

-- name: ListBooksByAuthor :many
SELECT DISTINCT b.*
FROM books b
JOIN book_authors ba ON ba.book_id = b.id
WHERE ba.author_id = $1
ORDER BY b.sort_title ASC, b.id ASC;
