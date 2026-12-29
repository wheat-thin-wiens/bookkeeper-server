-- name: GetBookByID :one
SELECT * FROM books
WHERE id = $1;

-- name: ListBooks :many
SELECT * FROM books
ORDER BY sort_title ASC, id ASC
LIMIT $1 OFFSET $2;

-- name: CountBooks :one
SELECT COUNT(*) FROM books;

-- name: CreateBook :one
INSERT INTO books (
    title,
    subtitle,
    sort_title,
    description,
    publisher,
    published_date,
    language,
    isbn_10,
    isbn_13,
    series_id,
    series_index,
    cover_path
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12
)
RETURNING *;

-- name: UpdateBook :one
UPDATE books
SET
    title = $2,
    subtitle = $3,
    sort_title = $4,
    description = $5,
    publisher = $6,
    published_date = $7,
    language = $8,
    isbn_10 = $9,
    isbn_13 = $10,
    series_id = $11,
    series_index = $12,
    cover_path = $13,
    updated_at = now()
WHERE id = $1
RETURNING *;

-- name: DeleteBook :execrows
DELETE FROM books
WHERE id = $1;

-- name: UpdateBookCoverPath :one
UPDATE books
SET
    cover_path = $2,
    updated_at = now()
WHERE id = $1
RETURNING *;

-- name: FindBooksByISBNs :many
SELECT * FROM books
WHERE (
    cardinality(sqlc.arg(isbn10s)::text[]) > 0
    AND isbn_10 IS NOT NULL
    AND regexp_replace(upper(isbn_10), '[^0-9X]', '', 'g') = ANY(sqlc.arg(isbn10s)::text[])
) OR (
    cardinality(sqlc.arg(isbn13s)::text[]) > 0
    AND isbn_13 IS NOT NULL
    AND regexp_replace(upper(isbn_13), '[^0-9X]', '', 'g') = ANY(sqlc.arg(isbn13s)::text[])
)
ORDER BY sort_title ASC, id ASC;

-- name: FindBooksByNormalizedTitles :many
SELECT * FROM books
WHERE cardinality(sqlc.arg(titles)::text[]) > 0
  AND (
      trim(regexp_replace(lower(title), '[^[:alnum:]]+', ' ', 'g')) = ANY(sqlc.arg(titles)::text[])
      OR trim(regexp_replace(lower(sort_title), '[^[:alnum:]]+', ' ', 'g')) = ANY(sqlc.arg(titles)::text[])
      OR trim(regexp_replace(lower(split_part(sort_title, ':', 1)), '[^[:alnum:]]+', ' ', 'g')) = ANY(sqlc.arg(titles)::text[])
  )
ORDER BY sort_title ASC, id ASC;
