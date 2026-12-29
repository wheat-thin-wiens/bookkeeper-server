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
	// ErrConflict is returned when a unique constraint (such as series or shelf name) is violated.
	ErrConflict = errors.New("catalog: already exists")
)

// Author represents an author attached to a book.
type Author struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	SortName string    `json:"sort_name"`
	Role     string    `json:"role"`
}

// AuthorSummary represents an author in catalog browse listings.
type AuthorSummary struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	SortName  string    `json:"sort_name"`
	BookCount int64     `json:"book_count"`
	CreatedAt time.Time `json:"created_at"`
}

// TagSummary represents a tag in catalog browse listings.
type TagSummary struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	BookCount int64     `json:"book_count"`
	CreatedAt time.Time `json:"created_at"`
}

// SeriesSummary is embedded on a Book when it belongs to a series.
type SeriesSummary struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	SortName string    `json:"sort_name"`
}

// Series represents a book series in listings.
type Series struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	SortName  string    `json:"sort_name"`
	BookCount int64     `json:"book_count"`
	CreatedAt time.Time `json:"created_at"`
}

// SeriesDetail pairs a series with its ordered books.
type SeriesDetail struct {
	Series
	Books []Book `json:"books"`
}

// CreateSeriesInput creates a new book series.
type CreateSeriesInput struct {
	Name     string  `json:"name"`
	SortName *string `json:"sort_name,omitempty"`
}

// UpdateSeriesInput updates an existing book series.
type UpdateSeriesInput struct {
	Name     *string `json:"name,omitempty"`
	SortName *string `json:"sort_name,omitempty"`
}

// Shelf represents a user-owned collection of books.
type Shelf struct {
	ID          uuid.UUID `json:"id"`
	UserID      uuid.UUID `json:"user_id"`
	Name        string    `json:"name"`
	Description *string   `json:"description,omitempty"`
	BookCount   int64     `json:"book_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ShelfDetail pairs a user shelf with its books.
type ShelfDetail struct {
	Shelf
	Books []Book `json:"books"`
}

// CreateShelfInput creates a new user shelf.
type CreateShelfInput struct {
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
}

// UpdateShelfInput updates an existing user shelf.
type UpdateShelfInput struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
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
	ID            uuid.UUID      `json:"id"`
	Title         string         `json:"title"`
	Subtitle      *string        `json:"subtitle,omitempty"`
	SortTitle     string         `json:"sort_title"`
	Description   *string        `json:"description,omitempty"`
	Publisher     *string        `json:"publisher,omitempty"`
	PublishedDate *string        `json:"published_date,omitempty"`
	Language      *string        `json:"language,omitempty"`
	ISBN10        *string        `json:"isbn_10,omitempty"`
	ISBN13        *string        `json:"isbn_13,omitempty"`
	Series        *SeriesSummary `json:"series,omitempty"`
	SeriesIndex   *float64       `json:"series_index,omitempty"`
	HasCover      bool           `json:"has_cover"`
	CoverPath     *string        `json:"-"`
	Authors       []Author       `json:"authors"`
	Tags          []string       `json:"tags"`
	Files         []BookFile     `json:"files"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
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

// CandidateBookQuery specifies normalized ISBNs and titles used to find potential duplicate books in the catalog.
type CandidateBookQuery struct {
	ISBN10s          []string
	ISBN13s          []string
	NormalizedTitles []string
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
	Title         *string    `json:"title"`
	Subtitle      *string    `json:"subtitle"`
	SortTitle     *string    `json:"sort_title"`
	Description   *string    `json:"description"`
	Publisher     *string    `json:"publisher"`
	PublishedDate *string    `json:"published_date"`
	Language      *string    `json:"language"`
	ISBN10        *string    `json:"isbn_10"`
	ISBN13        *string    `json:"isbn_13"`
	SeriesID      *uuid.UUID `json:"series_id"`
	ClearSeries   bool       `json:"clear_series"`
	SeriesIndex   *float64   `json:"series_index"`
	Authors       *[]string  `json:"authors"`
	Tags          *[]string  `json:"tags"`
}
