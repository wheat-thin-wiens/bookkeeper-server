-- name: SearchBooks :many
WITH q AS (
    SELECT
        websearch_to_tsquery('english', sqlc.arg(query)::text) AS en_q,
        websearch_to_tsquery('simple', sqlc.arg(query)::text) AS simple_q
)
SELECT
    b.id,
    ts_rank_cd(b.search_vector, q.en_q || q.simple_q)::real AS rank
FROM books b, q
WHERE b.search_vector @@ (q.en_q || q.simple_q)
ORDER BY rank DESC, b.sort_title ASC, b.id ASC
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: CountSearchBooks :one
WITH q AS (
    SELECT
        websearch_to_tsquery('english', sqlc.arg(query)::text) AS en_q,
        websearch_to_tsquery('simple', sqlc.arg(query)::text) AS simple_q
)
SELECT COUNT(*)
FROM books b, q
WHERE b.search_vector @@ (q.en_q || q.simple_q);
