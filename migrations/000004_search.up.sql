ALTER TABLE books
    ADD COLUMN search_vector TSVECTOR NOT NULL DEFAULT ''::tsvector;

CREATE INDEX idx_books_search_vector ON books USING GIN (search_vector);

CREATE OR REPLACE FUNCTION bookkeeper_compute_book_search_vector(p_book_id UUID)
RETURNS TSVECTOR
LANGUAGE sql
STABLE
AS $$
    SELECT
        setweight(
            to_tsvector('english',
                coalesce(b.title, '') || ' ' ||
                coalesce(authors_agg.names, '')
            ),
            'A'
        ) ||
        setweight(
            to_tsvector('simple',
                coalesce(b.title, '') || ' ' ||
                coalesce(authors_agg.names, '') || ' ' ||
                coalesce(b.isbn_10, '') || ' ' ||
                coalesce(b.isbn_13, '')
            ),
            'A'
        ) ||
        setweight(
            to_tsvector('english',
                coalesce(b.subtitle, '') || ' ' ||
                coalesce(s.name, '') || ' ' ||
                coalesce(tags_agg.names, '')
            ),
            'B'
        ) ||
        setweight(
            to_tsvector('english',
                coalesce(b.publisher, '') || ' ' ||
                coalesce(b.description, '')
            ),
            'C'
        )
    FROM books b
    LEFT JOIN series s ON s.id = b.series_id
    LEFT JOIN LATERAL (
        SELECT string_agg(a.name, ' ') AS names
        FROM book_authors ba
        JOIN authors a ON a.id = ba.author_id
        WHERE ba.book_id = b.id
    ) authors_agg ON true
    LEFT JOIN LATERAL (
        SELECT string_agg(t.name, ' ') AS names
        FROM book_tags bt
        JOIN tags t ON t.id = bt.tag_id
        WHERE bt.book_id = b.id
    ) tags_agg ON true
    WHERE b.id = p_book_id;
$$;

CREATE OR REPLACE FUNCTION bookkeeper_refresh_book_search_vector(p_book_id UUID)
RETURNS VOID
LANGUAGE plpgsql
AS $$
BEGIN
    UPDATE books
    SET search_vector = coalesce(bookkeeper_compute_book_search_vector(p_book_id), ''::tsvector)
    WHERE id = p_book_id;
END;
$$;

CREATE OR REPLACE FUNCTION bookkeeper_trg_books_search_vector()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
BEGIN
    PERFORM bookkeeper_refresh_book_search_vector(NEW.id);
    RETURN NULL;
END;
$$;

CREATE TRIGGER trg_books_search_vector
AFTER INSERT OR UPDATE OF title, subtitle, description, publisher, isbn_10, isbn_13, series_id
ON books
FOR EACH ROW
EXECUTE FUNCTION bookkeeper_trg_books_search_vector();

CREATE OR REPLACE FUNCTION bookkeeper_trg_book_link_search_vector()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        PERFORM bookkeeper_refresh_book_search_vector(OLD.book_id);
    ELSIF TG_OP = 'UPDATE' THEN
        PERFORM bookkeeper_refresh_book_search_vector(NEW.book_id);
        IF OLD.book_id IS DISTINCT FROM NEW.book_id THEN
            PERFORM bookkeeper_refresh_book_search_vector(OLD.book_id);
        END IF;
    ELSE
        PERFORM bookkeeper_refresh_book_search_vector(NEW.book_id);
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER trg_book_authors_search_vector
AFTER INSERT OR UPDATE OR DELETE ON book_authors
FOR EACH ROW
EXECUTE FUNCTION bookkeeper_trg_book_link_search_vector();

CREATE TRIGGER trg_book_tags_search_vector
AFTER INSERT OR UPDATE OR DELETE ON book_tags
FOR EACH ROW
EXECUTE FUNCTION bookkeeper_trg_book_link_search_vector();

CREATE OR REPLACE FUNCTION bookkeeper_trg_authors_search_vector()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
DECLARE
    rec RECORD;
BEGIN
    FOR rec IN SELECT DISTINCT book_id FROM book_authors WHERE author_id = NEW.id LOOP
        PERFORM bookkeeper_refresh_book_search_vector(rec.book_id);
    END LOOP;
    RETURN NULL;
END;
$$;

CREATE TRIGGER trg_authors_search_vector
AFTER UPDATE OF name ON authors
FOR EACH ROW
EXECUTE FUNCTION bookkeeper_trg_authors_search_vector();

CREATE OR REPLACE FUNCTION bookkeeper_trg_tags_search_vector()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
DECLARE
    rec RECORD;
BEGIN
    FOR rec IN SELECT DISTINCT book_id FROM book_tags WHERE tag_id = NEW.id LOOP
        PERFORM bookkeeper_refresh_book_search_vector(rec.book_id);
    END LOOP;
    RETURN NULL;
END;
$$;

CREATE TRIGGER trg_tags_search_vector
AFTER UPDATE OF name ON tags
FOR EACH ROW
EXECUTE FUNCTION bookkeeper_trg_tags_search_vector();

CREATE OR REPLACE FUNCTION bookkeeper_trg_series_search_vector()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
DECLARE
    rec RECORD;
BEGIN
    FOR rec IN SELECT id FROM books WHERE series_id = NEW.id LOOP
        PERFORM bookkeeper_refresh_book_search_vector(rec.id);
    END LOOP;
    RETURN NULL;
END;
$$;

CREATE TRIGGER trg_series_search_vector
AFTER UPDATE OF name ON series
FOR EACH ROW
EXECUTE FUNCTION bookkeeper_trg_series_search_vector();

-- Backfill existing books
UPDATE books
SET search_vector = coalesce(bookkeeper_compute_book_search_vector(id), ''::tsvector);
