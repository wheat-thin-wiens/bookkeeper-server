package reading

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/db"
	"bookkeeper-server/internal/ingest"
	"bookkeeper-server/internal/storage"
)

const (
	defaultListLimit int32 = 20
	maxListLimit     int32 = 100
	defaultColor           = "yellow"
	pgForeignKeyCode       = "23503"
)

// BookFileLookup fetches a book and its files through the catalog domain service.
type BookFileLookup interface {
	GetBook(ctx context.Context, id uuid.UUID) (catalog.Book, error)
}

// BookFileStorageUpdater is optionally implemented by BookFileLookup to update a book file's
// stored SHA-256, size, and storage key after stripping embedded PDF highlights.
type BookFileStorageUpdater interface {
	ReplaceBookFileStorage(ctx context.Context, bookID, fileID uuid.UUID, sha256Hex, storageKey string, sizeBytes int64) (catalog.BookFile, error)
}

// Service manages per-user reading progress, bookmarks, and annotations.
type Service struct {
	pool    *pgxpool.Pool
	queries *db.Queries
	books   BookFileLookup
	store   storage.Store
	logger  *slog.Logger
}

// NewService constructs a reading Service backed by PostgreSQL.
func NewService(pool *pgxpool.Pool) *Service {
	return &Service{
		pool:    pool,
		queries: db.New(pool),
		logger:  slog.Default(),
	}
}

// WithPDFImporter configures catalog + storage collaborators so existing PDF highlights
// are automatically detected and imported on first access or explicit request.
func (s *Service) WithPDFImporter(books BookFileLookup, store storage.Store, logger *slog.Logger) *Service {
	s.books = books
	s.store = store
	if logger != nil {
		s.logger = logger
	}
	return s
}

// UpsertProgress creates or updates a user's reading progress for a book.
func (s *Service) UpsertProgress(ctx context.Context, userID, bookID uuid.UUID, in UpsertProgressInput) (Progress, error) {
	loc, page, progress, status, err := normalizeProgressInput(in)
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
		Page:       page,
		Progress:   progress,
		Status:     status,
		StartedAt:  startedAt,
		FinishedAt: finishedAt,
	})
	if err != nil {
		return Progress{}, mapDBError("upsert reading progress", err)
	}

	return mapProgress(row), nil
}

func normalizeProgressInput(in UpsertProgressInput) (loc string, page *int32, progress float32, status string, err error) {
	if in.Progress < 0 || in.Progress > 1 {
		return "", nil, 0, "", fmt.Errorf("%w: progress must be between 0 and 1", ErrInvalidInput)
	}

	rawStatus := strings.ToLower(strings.TrimSpace(in.Status))
	status, err = resolveStatus(rawStatus, in.Progress)
	if err != nil {
		return "", nil, 0, "", err
	}

	// Explicit "unread" resets progress, location, and page cleanly.
	if rawStatus == StatusUnread {
		return "", nil, 0, StatusUnread, nil
	}

	// Explicit "finished" does not require location or page, though if provided they are normalized.
	if rawStatus == StatusFinished {
		if in.Page != nil && *in.Page < 1 {
			return "", nil, 0, "", fmt.Errorf("%w: page must be >= 1", ErrInvalidInput)
		}
		loc = strings.TrimSpace(in.Location)
		if loc == "" && in.Page != nil {
			loc = "page:" + strconv.Itoa(int(*in.Page))
		}
		return loc, in.Page, in.Progress, StatusFinished, nil
	}

	// Status is "reading" or omitted: location or page is required.
	loc, err = normalizeLocation(in.Location, in.Page)
	if err != nil {
		return "", nil, 0, "", err
	}
	return loc, in.Page, in.Progress, status, nil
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
	hasVisualRects := in.Position != nil && len(in.Position.Rects) > 0
	if quote == nil && note == nil && !hasVisualRects {
		return Annotation{}, fmt.Errorf("%w: at least one of quote, note, or position rects is required", ErrInvalidInput)
	}

	posBytes, err := marshalPosition(in.Position)
	if err != nil {
		return Annotation{}, err
	}

	color := strings.ToLower(strings.TrimSpace(in.Color))
	if color == "" {
		color = defaultColor
	}

	row, err := s.queries.CreateAnnotation(ctx, db.CreateAnnotationParams{
		UserID:      userID,
		BookID:      bookID,
		Location:    loc,
		Page:        in.Page,
		Quote:       quote,
		Note:        note,
		Color:       color,
		Position:    posBytes,
		Source:      SourceUser,
		ExternalRef: nil,
	})
	if err != nil {
		return Annotation{}, mapDBError("create annotation", err)
	}
	return mapAnnotation(row), nil
}

// ListAnnotations returns all annotations for a user in a book.
// New users start clean by default; embedded PDF highlights are only imported on explicit request.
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

// ImportPDFHighlights scans a book's PDF file(s) for embedded highlights and imports any
// that do not already exist for userID (idempotent via external_ref).
func (s *Service) ImportPDFHighlights(ctx context.Context, userID, bookID uuid.UUID) (ImportPDFResult, error) {
	if s.books == nil || s.store == nil {
		return ImportPDFResult{}, fmt.Errorf("reading: pdf importer not configured")
	}

	imported, err := s.importPDFHighlights(ctx, userID, bookID, true)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			return ImportPDFResult{}, ErrNotFound
		}
		return ImportPDFResult{}, err
	}

	rows, err := s.queries.ListAnnotations(ctx, db.ListAnnotationsParams{
		UserID: userID,
		BookID: bookID,
	})
	if err != nil {
		return ImportPDFResult{}, fmt.Errorf("reading: list annotations after import: %w", err)
	}
	items := make([]Annotation, 0, len(rows))
	for _, r := range rows {
		items = append(items, mapAnnotation(r))
	}

	return ImportPDFResult{
		Imported: imported,
		Items:    items,
	}, nil
}

func (s *Service) importPDFHighlights(ctx context.Context, userID, bookID uuid.UUID, force bool) (int, error) {
	book, err := s.books.GetBook(ctx, bookID)
	if err != nil {
		return 0, err
	}

	totalImported := 0
	for _, f := range book.Files {
		if !strings.EqualFold(f.Format, "pdf") {
			continue
		}

		if !force {
			alreadyScanned, err := s.queries.HasAnnotationImport(ctx, db.HasAnnotationImportParams{
				UserID:     userID,
				BookID:     bookID,
				FileSha256: f.SHA256,
			})
			if err != nil {
				return totalImported, fmt.Errorf("reading: check annotation import: %w", err)
			}
			if alreadyScanned {
				continue
			}
		}

		pdfFile, err := s.store.OpenOriginal(ctx, f.StorageKey)
		if err != nil {
			return totalImported, fmt.Errorf("reading: open pdf for highlight scan: %w", err)
		}
		highlights, extractErr := ingest.ExtractPDFHighlights(ctx, pdfFile)
		_ = pdfFile.Close()
		if extractErr != nil {
			return totalImported, fmt.Errorf("reading: extract pdf highlights: %w", extractErr)
		}

		importedForFile := 0
		for _, h := range highlights {
			rects := make([]Rect, 0, len(h.Rects))
			for _, r := range h.Rects {
				rects = append(rects, Rect{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height})
			}
			posBytes, err := marshalPosition(&AnnotationPosition{Rects: rects})
			if err != nil {
				continue
			}
			page := h.Page
			ref := h.ExternalRef
			_, err = s.queries.ImportAnnotation(ctx, db.ImportAnnotationParams{
				UserID:      userID,
				BookID:      bookID,
				Location:    "page:" + strconv.Itoa(int(page)),
				Page:        &page,
				Quote:       h.Quote,
				Note:        h.Note,
				Color:       h.Color,
				Position:    posBytes,
				ExternalRef: &ref,
			})
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					// Already imported (deduplicated by external_ref)
					continue
				}
				return totalImported, fmt.Errorf("reading: import annotation: %w", err)
			}
			importedForFile++
		}

		if err := s.queries.RecordAnnotationImport(ctx, db.RecordAnnotationImportParams{
			UserID:        userID,
			BookID:        bookID,
			FileSha256:    f.SHA256,
			ImportedCount: int32(importedForFile),
		}); err != nil {
			return totalImported, fmt.Errorf("reading: record annotation import: %w", err)
		}

		totalImported += importedForFile
	}

	return totalImported, nil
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

	posBytes := existing.Position
	if in.Position != nil {
		var err error
		posBytes, err = marshalPosition(in.Position)
		if err != nil {
			return Annotation{}, err
		}
	}

	hasVisualRects := len(posBytes) > 0 && string(posBytes) != "null"
	if quote == nil && note == nil && !hasVisualRects {
		return Annotation{}, fmt.Errorf("%w: at least one of quote, note, or position rects is required", ErrInvalidInput)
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
		ID:       annotationID,
		UserID:   userID,
		BookID:   bookID,
		Quote:    quote,
		Note:     note,
		Color:    color,
		Position: posBytes,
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

// DeleteAllAnnotations deletes all annotations owned by userID for bookID and strips
// embedded highlights/markup annotations from the book's stored PDF file(s).
func (s *Service) DeleteAllAnnotations(ctx context.Context, userID, bookID uuid.UUID) (int64, error) {
	rows, err := s.queries.DeleteAllBookAnnotations(ctx, db.DeleteAllBookAnnotationsParams{
		UserID: userID,
		BookID: bookID,
	})
	if err != nil {
		return 0, fmt.Errorf("reading: delete all annotations: %w", err)
	}

	if err := s.stripBookPDFHighlights(ctx, bookID); err != nil {
		return rows, err
	}
	return rows, nil
}

func (s *Service) stripBookPDFHighlights(ctx context.Context, bookID uuid.UUID) error {
	if s.books == nil || s.store == nil {
		return nil
	}
	updater, ok := s.books.(BookFileStorageUpdater)
	if !ok {
		return nil
	}

	book, err := s.books.GetBook(ctx, bookID)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("reading: load book for highlight stripping: %w", err)
	}

	for _, f := range book.Files {
		if !strings.EqualFold(f.Format, "pdf") {
			continue
		}
		if err := s.stripSinglePDFFile(ctx, updater, bookID, f); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) stripSinglePDFFile(ctx context.Context, updater BookFileStorageUpdater, bookID uuid.UUID, f catalog.BookFile) error {
	pdfFile, err := s.store.OpenOriginal(ctx, f.StorageKey)
	if err != nil {
		return fmt.Errorf("reading: open pdf for highlight stripping: %w", err)
	}

	if ingest.CountPDFHighlights(ctx, pdfFile) == 0 {
		_ = pdfFile.Close()
		return nil
	}

	if _, err := pdfFile.Seek(0, io.SeekStart); err != nil {
		_ = pdfFile.Close()
		return fmt.Errorf("reading: rewind pdf for highlight stripping: %w", err)
	}

	cleanedTmp, err := os.CreateTemp("", "bookkeeper-strip-*.pdf")
	if err != nil {
		_ = pdfFile.Close()
		return fmt.Errorf("reading: create temp file for highlight stripping: %w", err)
	}
	cleanedPath := cleanedTmp.Name()
	defer func() {
		_ = cleanedTmp.Close()
		_ = os.Remove(cleanedPath)
	}()

	hasher := sha256.New()
	stripErr := ingest.StripPDFAnnotations(ctx, pdfFile, io.MultiWriter(cleanedTmp, hasher))
	_ = pdfFile.Close()
	if stripErr != nil {
		return fmt.Errorf("reading: strip pdf highlights: %w", stripErr)
	}

	newHashHex := hex.EncodeToString(hasher.Sum(nil))
	if _, err := cleanedTmp.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("reading: rewind stripped pdf: %w", err)
	}

	newStorageKey, newSize, err := s.store.PutOriginal(ctx, newHashHex, f.Format, cleanedTmp)
	if err != nil {
		return fmt.Errorf("reading: store stripped pdf: %w", err)
	}

	if _, err := updater.ReplaceBookFileStorage(ctx, bookID, f.ID, newHashHex, newStorageKey, newSize); err != nil {
		return fmt.Errorf("reading: update book file after highlight stripping: %w", err)
	}

	if f.StorageKey != newStorageKey {
		if delErr := s.store.DeleteOriginal(ctx, f.StorageKey); delErr != nil && s.logger != nil {
			s.logger.Warn("failed to remove old highlighted pdf after stripping",
				slog.String("book_id", bookID.String()),
				slog.String("storage_key", f.StorageKey),
				slog.Any("error", delErr),
			)
		}
	}
	_ = s.store.DeleteDerived(ctx, fmt.Sprintf("clean/%s.pdf", f.SHA256))
	return nil
}

func marshalPosition(pos *AnnotationPosition) ([]byte, error) {
	if pos == nil {
		return nil, nil
	}
	for _, r := range pos.Rects {
		if r.X < 0 || r.X > 1 || r.Y < 0 || r.Y > 1 || r.Width <= 0 || r.Height <= 0 {
			return nil, fmt.Errorf("%w: position rects must use normalized 0..1 coordinates with positive width and height", ErrInvalidInput)
		}
	}
	b, err := json.Marshal(pos)
	if err != nil {
		return nil, fmt.Errorf("reading: marshal position: %w", err)
	}
	return b, nil
}

func unmarshalPosition(raw []byte) *AnnotationPosition {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var pos AnnotationPosition
	if err := json.Unmarshal(raw, &pos); err != nil {
		return nil
	}
	return &pos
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
		Position:  unmarshalPosition(row.Position),
		Source:    row.Source,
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
