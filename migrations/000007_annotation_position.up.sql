ALTER TABLE annotations
    ADD COLUMN position JSONB,
    ADD COLUMN source TEXT NOT NULL DEFAULT 'user',
    ADD COLUMN external_ref TEXT,
    ADD CONSTRAINT annotations_source_check CHECK (source IN ('user', 'pdf_import'));

CREATE UNIQUE INDEX idx_annotations_user_book_external_ref
    ON annotations (user_id, book_id, external_ref)
    WHERE external_ref IS NOT NULL;

CREATE TABLE annotation_imports (
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    book_id UUID NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    file_sha256 CHAR(64) NOT NULL,
    imported_count INT NOT NULL DEFAULT 0,
    imported_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, book_id, file_sha256)
);
