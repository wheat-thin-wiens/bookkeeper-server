package reading

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

const (
	StatusUnread   = "unread"
	StatusReading  = "reading"
	StatusFinished = "finished"

	SourceUser      = "user"
	SourcePDFImport = "pdf_import"
)

var (
	// ErrNotFound is returned when progress, bookmark, annotation, or target book does not exist.
	ErrNotFound = errors.New("reading: not found")
	// ErrInvalidInput is returned when caller input fails validation.
	ErrInvalidInput = errors.New("reading: invalid input")
)

// Progress tracks a user's reading position and status in a book.
type Progress struct {
	UserID     uuid.UUID  `json:"user_id"`
	BookID     uuid.UUID  `json:"book_id"`
	Location   string     `json:"location"`
	Page       *int32     `json:"page,omitempty"`
	Progress   float32    `json:"progress"`
	Status     string     `json:"status"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// UpsertProgressInput updates a user's reading position for a book.
type UpsertProgressInput struct {
	Location string  `json:"location"`
	Page     *int32  `json:"page,omitempty"`
	Progress float32 `json:"progress"`
	Status   string  `json:"status,omitempty"`
}

// Bookmark marks a specific location/page in a book for a user.
type Bookmark struct {
	ID        uuid.UUID `json:"id"`
	UserID    uuid.UUID `json:"user_id"`
	BookID    uuid.UUID `json:"book_id"`
	Location  string    `json:"location"`
	Page      *int32    `json:"page,omitempty"`
	Label     *string   `json:"label,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// CreateBookmarkInput creates a new bookmark.
type CreateBookmarkInput struct {
	Location string  `json:"location"`
	Page     *int32  `json:"page,omitempty"`
	Label    *string `json:"label,omitempty"`
}

// Rect is a normalized 0..1 page-relative rectangle (top-left origin) for visual PDF highlights.
type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// AnnotationPosition holds the visual highlight geometry on a page.
type AnnotationPosition struct {
	Rects []Rect `json:"rects"`
}

// Annotation represents a highlight and/or note anchored to a location in a book.
type Annotation struct {
	ID        uuid.UUID           `json:"id"`
	UserID    uuid.UUID           `json:"user_id"`
	BookID    uuid.UUID           `json:"book_id"`
	Location  string              `json:"location"`
	Page      *int32              `json:"page,omitempty"`
	Quote     *string             `json:"quote,omitempty"`
	Note      *string             `json:"note,omitempty"`
	Color     string              `json:"color"`
	Position  *AnnotationPosition `json:"position,omitempty"`
	Source    string              `json:"source"`
	CreatedAt time.Time           `json:"created_at"`
	UpdatedAt time.Time           `json:"updated_at"`
}

// CreateAnnotationInput creates a new annotation.
type CreateAnnotationInput struct {
	Location string              `json:"location"`
	Page     *int32              `json:"page,omitempty"`
	Quote    *string             `json:"quote,omitempty"`
	Note     *string             `json:"note,omitempty"`
	Color    string              `json:"color,omitempty"`
	Position *AnnotationPosition `json:"position,omitempty"`
}

// UpdateAnnotationInput updates an existing annotation's quote, note, color, or position.
type UpdateAnnotationInput struct {
	Quote    *string             `json:"quote,omitempty"`
	Note     *string             `json:"note,omitempty"`
	Color    *string             `json:"color,omitempty"`
	Position *AnnotationPosition `json:"position,omitempty"`
}

// ImportPDFResult reports the outcome of scanning a book's PDF for embedded highlights.
type ImportPDFResult struct {
	Imported int          `json:"imported"`
	Items    []Annotation `json:"items"`
}
