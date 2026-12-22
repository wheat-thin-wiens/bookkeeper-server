package reading

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"bookkeeper-server/internal/db"
)

const (
	defaultListLimit int32 = 20
	maxListLimit     int32 = 100
	defaultColor           = "yellow"
	pgForeignKeyCode       = "23503"
)

// Service manages per-user reading progress, bookmarks, and annotations.
type Service struct {
	queries *db.Queries
}

// NewService constructs a reading Service backed by PostgreSQL.
func NewService(pool *pgxpool.Pool) *Service {
	return &Service{
		queries: db.New(pool),
	}
}

// UpsertProgress creates or updates a user's reading progress for a book.
func (s *Service) UpsertProgress(ctx context.Context, userID, bookID uuid.UUID, in UpsertProgressInput) (Progress, error) {
	loc, err := normalizeLocation(in.Location, in.Page)
	if err != nil {
		return Progress{}, err
	}
	if in.Progress < 0 || in.Progress > 1 {
		return Progress{}, fmt.Errorf("%w: progress must be between 0 and 1", ErrInvalidInput)
	}
	status, err := resolveStatus(in.Status, in.Progress)
	if err != nil {
		return Progress{}, err
	}

	now := time.Now().UTC()
	var startedAt *time.Time
	var finishedAt *time.Time
	if status == StatusReading || status == StatusFinished {
		startedAt = &now
	}
	if status == StatusFinished {
		finishedAt = &now
	}

	row, err := s.queries.UpsertReadingProgress(ctx, db.UpsertReadingProgressParams{
		UserID:     userID,
		BookID:     bookID,
		Location:   loc,
		Page:       in.Page,
		Progress:   in.Progress,
		Status:     status,
		StartedAt:  startedAt,
		FinishedAt: finishedAt,
	})
	if err != nil {
		return Progress{}, mapDBError("upsert reading progress", err)
	}

	return mapProgress(row), nil
}

// GetProgress fetches a user's reading progress for a specific book.
func (s *Service) GetProgress(ctx context.Context, userID, bookID uuid.UUID) (Progress, error) {
	row, err := s.queries.GetReadingProgress(ctx, db.GetReadingProgressParams{
		UserID: userID,
		BookID: bookID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Progress{}, ErrNotFound
		}
		return Progress{}, fmt.Errorf("reading: get progress: %w", err)
	}
	return mapProgress(row), nil
}

// ListProgress returns a user's most recently updated reading progress entries ("Continue Reading").
func (s *Service) ListProgress(ctx context.Context, userID uuid.UUID, limit, offset int32) ([]Progress, error) {
	if limit <= 0 {
		limit = defaultListLimit
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	if offset < 0 {
		offset = 0
	}

	rows, err := s.queries.ListUserReadingProgress(ctx, db.ListUserReadingProgressParams{
		UserID: userID,
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return nil, fmt.Errorf("reading: list progress: %w", err)
	}

	items := make([]Progress, 0, len(rows))
	for _, r := range rows {
		items = append(items, mapProgress(r))
	}
	return items, nil
}

// CreateBookmark adds a bookmark for a user in a book.
func (s *Service) CreateBookmark(ctx context.Context, userID, bookID uuid.UUID, in CreateBookmarkInput) (Bookmark, error) {
	loc, err := normalizeLocation(in.Location, in.Page)
	if err != nil {
		return Bookmark{}, err
	}

	row, err := s.queries.CreateBookmark(ctx, db.CreateBookmarkParams{
		UserID:   userID,
		BookID:   bookID,
		Location: loc,
		Page:     in.Page,
		Label:    trimOptional(in.Label),
	})
	if err != nil {
		return Bookmark{}, mapDBError("create bookmark", err)
	}
	return mapBookmark(row), nil
}

// ListBookmarks returns all bookmarks for a user in a book.
func (s *Service) ListBookmarks(ctx context.Context, userID, bookID uuid.UUID) ([]Bookmark, error) {
	rows, err := s.queries.ListBookmarks(ctx, db.ListBookmarksParams{
		UserID: userID,
		BookID: bookID,
	})
	if err != nil {
		return nil, fmt.Errorf("reading: list bookmarks: %w", err)
	}

	items := make([]Bookmark, 0, len(rows))
	for _, r := range rows {
		items = append(items, mapBookmark(r))
	}
	return items, nil
}

// DeleteBookmark deletes a bookmark belonging to userID and bookID.
func (s *Service) DeleteBookmark(ctx context.Context, userID, bookID, bookmarkID uuid.UUID) error {
	rows, err := s.queries.DeleteBookmark(ctx, db.DeleteBookmarkParams{
		ID:     bookmarkID,
		UserID: userID,
		BookID: bookID,
	})
	if err != nil {
		return fmt.Errorf("reading: delete bookmark: %w", err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

// CreateAnnotation adds a highlight or note for a user in a book.
func (s *Service) CreateAnnotation(ctx context.Context, userID, bookID uuid.UUID, in CreateAnnotationInput) (Annotation, error) {
	loc, err := normalizeLocation(in.Location, in.Page)
	if err != nil {
		return Annotation{}, err
	}

	quote := trimOptional(in.Quote)
	note := trimOptional(in.Note)
	if quote == nil && note == nil {
		return Annotation{}, fmt.Errorf("%w: at least one of quote or note is required", ErrInvalidInput)
	}

	color := strings.ToLower(strings.TrimSpace(in.Color))
	if color == "" {
		color = defaultColor
	}

	row, err := s.queries.CreateAnnotation(ctx, db.CreateAnnotationParams{
		UserID:   userID,
		BookID:   bookID,
		Location: loc,
		Page:     in.Page,
		Quote:    quote,
		Note:     note,
		Color:    color,
	})
	if err != nil {
		return Annotation{}, mapDBError("create annotation", err)
	}
	return mapAnnotation(row), nil
}

// ListAnnotations returns all annotations for a user in a book.
func (s *Service) ListAnnotations(ctx context.Context, userID, bookID uuid.UUID) ([]Annotation, error) {
	rows, err := s.queries.ListAnnotations(ctx, db.ListAnnotationsParams{
		UserID: userID,
		BookID: bookID,
	})
	if err != nil {
		return nil, fmt.Errorf("reading: list annotations: %w", err)
	}

	items := make([]Annotation, 0, len(rows))
	for _, r := range rows {
		items = append(items, mapAnnotation(r))
	}
	return items, nil
}

// UpdateAnnotation edits an existing annotation owned by userID in bookID.
func (s *Service) UpdateAnnotation(ctx context.Context, userID, bookID, annotationID uuid.UUID, in UpdateAnnotationInput) (Annotation, error) {
	existing, err := s.queries.GetAnnotation(ctx, db.GetAnnotationParams{
		ID:     annotationID,
		UserID: userID,
		BookID: bookID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Annotation{}, ErrNotFound
		}
		return Annotation{}, fmt.Errorf("reading: get annotation: %w", err)
	}

	quote := existing.Quote
	if in.Quote != nil {
		quote = trimOptional(in.Quote)
	}
	note := existing.Note
	if in.Note != nil {
		note = trimOptional(in.Note)
	}
	if quote == nil && note == nil {
		return Annotation{}, fmt.Errorf("%w: at least one of quote or note is required", ErrInvalidInput)
	}

	color := existing.Color
	if in.Color != nil {
		c := strings.ToLower(strings.TrimSpace(*in.Color))
		if c == "" {
			return Annotation{}, fmt.Errorf("%w: color cannot be empty", ErrInvalidInput)
		}
		color = c
	}

	row, err := s.queries.UpdateAnnotation(ctx, db.UpdateAnnotationParams{
		ID:     annotationID,
		UserID: userID,
		BookID: bookID,
		Quote:  quote,
		Note:   note,
		Color:  color,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Annotation{}, ErrNotFound
		}
		return Annotation{}, fmt.Errorf("reading: update annotation: %w", err)
	}
	return mapAnnotation(row), nil
}

// DeleteAnnotation deletes an annotation owned by userID in bookID.
func (s *Service) DeleteAnnotation(ctx context.Context, userID, bookID, annotationID uuid.UUID) error {
	rows, err := s.queries.DeleteAnnotation(ctx, db.DeleteAnnotationParams{
		ID:     annotationID,
		UserID: userID,
		BookID: bookID,
	})
	if err != nil {
		return fmt.Errorf("reading: delete annotation: %w", err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

func normalizeLocation(raw string, page *int32) (string, error) {
	if page != nil && *page < 1 {
		return "", fmt.Errorf("%w: page must be >= 1", ErrInvalidInput)
	}
	loc := strings.TrimSpace(raw)
	if loc == "" && page != nil {
		loc = "page:" + strconv.Itoa(int(*page))
	}
	if loc == "" {
		return "", fmt.Errorf("%w: location or page is required", ErrInvalidInput)
	}
	return loc, nil
}

func resolveStatus(raw string, progress float32) (string, error) {
	status := strings.ToLower(strings.TrimSpace(raw))
	if status == "" {
		switch {
		case progress >= 1:
			return StatusFinished, nil
		case progress > 0:
			return StatusReading, nil
		default:
			return StatusUnread, nil
		}
	}
	switch status {
	case StatusUnread, StatusReading, StatusFinished:
		return status, nil
	default:
		return "", fmt.Errorf("%w: status must be unread, reading, or finished", ErrInvalidInput)
	}
}

func mapProgress(row db.ReadingProgress) Progress {
	return Progress{
		UserID:     row.UserID,
		BookID:     row.BookID,
		Location:   row.Location,
		Page:       row.Page,
		Progress:   row.Progress,
		Status:     row.Status,
		StartedAt:  row.StartedAt,
		FinishedAt: row.FinishedAt,
		UpdatedAt:  row.UpdatedAt,
	}
}

func mapBookmark(row db.Bookmark) Bookmark {
	return Bookmark{
		ID:        row.ID,
		UserID:    row.UserID,
		BookID:    row.BookID,
		Location:  row.Location,
		Page:      row.Page,
		Label:     row.Label,
		CreatedAt: row.CreatedAt,
	}
}

func mapAnnotation(row db.Annotation) Annotation {
	return Annotation{
		ID:        row.ID,
		UserID:    row.UserID,
		BookID:    row.BookID,
		Location:  row.Location,
		Page:      row.Page,
		Quote:     row.Quote,
		Note:      row.Note,
		Color:     row.Color,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
}

func trimOptional(s *string) *string {
	if s == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func mapDBError(op string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgForeignKeyCode {
		return ErrNotFound
	}
	return fmt.Errorf("reading: %s: %w", op, err)
}
