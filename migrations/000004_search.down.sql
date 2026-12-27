DROP TRIGGER IF EXISTS trg_series_search_vector ON series;
DROP TRIGGER IF EXISTS trg_tags_search_vector ON tags;
DROP TRIGGER IF EXISTS trg_authors_search_vector ON authors;
DROP TRIGGER IF EXISTS trg_book_tags_search_vector ON book_tags;
DROP TRIGGER IF EXISTS trg_book_authors_search_vector ON book_authors;
DROP TRIGGER IF EXISTS trg_books_search_vector ON books;

DROP FUNCTION IF EXISTS bookkeeper_trg_series_search_vector();
DROP FUNCTION IF EXISTS bookkeeper_trg_tags_search_vector();
DROP FUNCTION IF EXISTS bookkeeper_trg_authors_search_vector();
DROP FUNCTION IF EXISTS bookkeeper_trg_book_link_search_vector();
DROP FUNCTION IF EXISTS bookkeeper_trg_books_search_vector();
DROP FUNCTION IF EXISTS bookkeeper_refresh_book_search_vector(UUID);
DROP FUNCTION IF EXISTS bookkeeper_compute_book_search_vector(UUID);

DROP INDEX IF EXISTS idx_books_search_vector;
ALTER TABLE books DROP COLUMN IF EXISTS search_vector;
