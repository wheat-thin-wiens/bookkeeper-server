-- name: ListSeries :many
SELECT
    s.id,
    s.name,
    s.sort_name,
    s.created_at,
    COUNT(b.id) AS book_count
FROM series s
LEFT JOIN books b ON b.series_id = s.id
GROUP BY s.id
ORDER BY s.sort_name ASC, s.id ASC;

-- name: GetSeriesByID :one
SELECT * FROM series
WHERE id = $1;

-- name: CreateSeries :one
INSERT INTO series (name, sort_name)
VALUES ($1, $2)
RETURNING *;

-- name: UpdateSeries :one
UPDATE series
SET name = $2, sort_name = $3
WHERE id = $1
RETURNING *;

-- name: DeleteSeries :execrows
DELETE FROM series
WHERE id = $1;

-- name: ListBooksBySeries :many
SELECT * FROM books
WHERE series_id = $1
ORDER BY series_index ASC NULLS LAST, sort_title ASC, id ASC;
