DROP TABLE IF EXISTS annotation_imports;
DROP INDEX IF EXISTS idx_annotations_user_book_external_ref;

ALTER TABLE annotations
    DROP CONSTRAINT IF EXISTS annotations_source_check,
    DROP COLUMN IF EXISTS external_ref,
    DROP COLUMN IF EXISTS source,
    DROP COLUMN IF EXISTS position;
