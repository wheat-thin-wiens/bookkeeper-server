CREATE TABLE reading_progress (
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    book_id UUID NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    location TEXT NOT NULL,
    page INT,
    progress REAL NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'reading',
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, book_id),
    CONSTRAINT reading_progress_range CHECK (progress >= 0 AND progress <= 1),
    CONSTRAINT reading_progress_status CHECK (status IN ('unread', 'reading', 'finished'))
);

CREATE INDEX idx_reading_progress_user_updated ON reading_progress (user_id, updated_at DESC);

CREATE TABLE bookmarks (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    book_id UUID NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    location TEXT NOT NULL,
    page INT,
    label TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_bookmarks_user_book ON bookmarks (user_id, book_id, created_at DESC);

CREATE TABLE annotations (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    book_id UUID NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    location TEXT NOT NULL,
    page INT,
    quote TEXT,
    note TEXT,
    color TEXT NOT NULL DEFAULT 'yellow',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_annotations_user_book ON annotations (user_id, book_id, created_at DESC);
