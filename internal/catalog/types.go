package catalog

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

var (
	// ErrNotFound is returned when a requested catalog entity does not exist.
	ErrNotFound = errors.New("catalog: not found")
	// ErrInvalidInput is returned when caller input fails domain validation.
	ErrInvalidInput = errors.New("catalog: invalid input")
)

// Author represents an author attached to a book.
type Author struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	SortName string    `json:"sort_name"`
	Role     string    `json:"role"`
}

// BookFile represents an immutable stored book file linked to a book.
type BookFile struct {
	ID               uuid.UUID `json:"id"`
	BookID           uuid.UUID `json:"book_id"`
	SHA256           string    `json:"sha256"`
	Format           string    `json:"format"`
	MimeType         string    `json:"mime_type"`
	SizeBytes        int64     `json:"size_bytes"`
	OriginalFilename string    `json:"original_filename"`
	StorageKey       string    `json:"-"`
	PageCount        *int32    `json:"page_count,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// Book is the full catalog representation of a book.
type Book struct {
	ID            uuid.UUID  `json:"id"`
	Title         string     `json:"title"`
	Subtitle      *string    `json:"subtitle,omitempty"`
	SortTitle     string     `json:"sort_title"`
	Description   *string    `json:"description,omitempty"`
	Publisher     *string    `json:"publisher,omitempty"`
	PublishedDate *string    `json:"published_date,omitempty"`
	Language      *string    `json:"language,omitempty"`
	ISBN10        *string    `json:"isbn_10,omitempty"`
	ISBN13        *string    `json:"isbn_13,omitempty"`
	HasCover      bool       `json:"has_cover"`
	CoverPath     *string    `json:"-"`
	Authors       []Author   `json:"authors"`
	Tags          []string   `json:"tags"`
	Files         []BookFile `json:"files"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// ListBooksParams controls pagination for listing books.
type ListBooksParams struct {
	Limit  int32
	Offset int32
}

// ListBooksResult holds a paginated page of books.
type ListBooksResult struct {
	Items  []Book `json:"items"`
	Total  int64  `json:"total"`
	Limit  int32  `json:"limit"`
	Offset int32  `json:"offset"`
}

// IngestBookInput contains extracted metadata and file info from ingest.
type IngestBookInput struct {
	Title            string
	Subtitle         *string
	Description      *string
	Publisher        *string
	PublishedDate    *string
	Language         *string
	ISBN10           *string
	ISBN13           *string
	CoverPath        *string
	Authors          []string
	Tags             []string
	SHA256           string
	Format           string
	MimeType         string
	SizeBytes        int64
	OriginalFilename string
	StorageKey       string
	PageCount        *int32
}

// UpdateBookInput contains user-authored metadata edits.
// Nil pointer fields keep their existing values; non-nil slices replace authors/tags.
type UpdateBookInput struct {
	Title         *string   `json:"title"`
	Subtitle      *string   `json:"subtitle"`
	SortTitle     *string   `json:"sort_title"`
	Description   *string   `json:"description"`
	Publisher     *string   `json:"publisher"`
	PublishedDate *string   `json:"published_date"`
	Language      *string   `json:"language"`
	ISBN10        *string   `json:"isbn_10"`
	ISBN13        *string   `json:"isbn_13"`
	Authors       *[]string `json:"authors"`
	Tags          *[]string `json:"tags"`
}
