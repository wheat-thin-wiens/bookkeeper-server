CREATE TABLE series (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL UNIQUE,
    sort_name TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE books (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    title TEXT NOT NULL,
    subtitle TEXT,
    sort_title TEXT NOT NULL,
    description TEXT,
    publisher TEXT,
    published_date TEXT,
    language TEXT,
    isbn_10 TEXT,
    isbn_13 TEXT,
    series_id UUID REFERENCES series(id) ON DELETE SET NULL,
    series_index NUMERIC(6, 2),
    cover_path TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_books_sort_title ON books (sort_title);
CREATE INDEX idx_books_series_id ON books (series_id) WHERE series_id IS NOT NULL;
CREATE INDEX idx_books_created_at ON books (created_at DESC);

CREATE TABLE book_files (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    book_id UUID NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    sha256 CHAR(64) NOT NULL UNIQUE,
    format TEXT NOT NULL,
    mime_type TEXT NOT NULL,
    size_bytes BIGINT NOT NULL,
    original_filename TEXT NOT NULL,
    storage_key TEXT NOT NULL,
    page_count INT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_book_files_book_id ON book_files (book_id);

CREATE TABLE authors (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    sort_name TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_authors_sort_name ON authors (sort_name);

CREATE TABLE book_authors (
    book_id UUID NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    author_id UUID NOT NULL REFERENCES authors(id) ON DELETE CASCADE,
    role TEXT NOT NULL DEFAULT 'author',
    position SMALLINT NOT NULL DEFAULT 0,
    PRIMARY KEY (book_id, author_id, role)
);

CREATE INDEX idx_book_authors_author_id ON book_authors (author_id);

CREATE TABLE tags (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE book_tags (
    book_id UUID NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    tag_id UUID NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    PRIMARY KEY (book_id, tag_id)
);

CREATE INDEX idx_book_tags_tag_id ON book_tags (tag_id);
