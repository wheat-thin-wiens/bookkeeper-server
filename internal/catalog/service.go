package catalog

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"bookkeeper-server/internal/db"
)

const (
	defaultListLimit  int32 = 24
	maxListLimit      int32 = 100
	pgUniqueViolation       = "23505"
	pgForeignKeyError       = "23503"
)

// Service manages books, authors, tags, and book file records.
type Service struct {
	pool    *pgxpool.Pool
	queries *db.Queries
}

// NewService constructs a catalog Service backed by PostgreSQL.
func NewService(pool *pgxpool.Pool) *Service {
	return &Service{
		pool:    pool,
		queries: db.New(pool),
	}
}

// ListBooks returns a paginated list of books with their authors, tags, and files.
func (s *Service) ListBooks(ctx context.Context, params ListBooksParams) (ListBooksResult, error) {
	limit := params.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	offset := params.Offset
	if offset < 0 {
		offset = 0
	}

	total, err := s.queries.CountBooks(ctx)
	if err != nil {
		return ListBooksResult{}, fmt.Errorf("catalog: count books: %w", err)
	}

	rows, err := s.queries.ListBooks(ctx, db.ListBooksParams{
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return ListBooksResult{}, fmt.Errorf("catalog: list books: %w", err)
	}

	items := make([]Book, 0, len(rows))
	for _, row := range rows {
		book, err := s.hydrateBook(ctx, s.queries, row)
		if err != nil {
			return ListBooksResult{}, err
		}
		items = append(items, book)
	}

	return ListBooksResult{
		Items:  items,
		Total:  total,
		Limit:  limit,
		Offset: offset,
	}, nil
}

// GetBook fetches a single book by ID with authors, tags, and files.
func (s *Service) GetBook(ctx context.Context, id uuid.UUID) (Book, error) {
	row, err := s.queries.GetBookByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Book{}, ErrNotFound
		}
		return Book{}, fmt.Errorf("catalog: get book: %w", err)
	}
	return s.hydrateBook(ctx, s.queries, row)
}

// GetBookFile fetches a single file belonging to a book.
func (s *Service) GetBookFile(ctx context.Context, bookID, fileID uuid.UUID) (BookFile, error) {
	row, err := s.queries.GetBookFileByID(ctx, db.GetBookFileByIDParams{
		ID:     fileID,
		BookID: bookID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return BookFile{}, ErrNotFound
		}
		return BookFile{}, fmt.Errorf("catalog: get book file: %w", err)
	}
	return mapBookFile(row), nil
}

// ReplaceBookFileStorage updates a book file's content hash, size, and storage key
// (for example, after stripping embedded PDF annotations).
func (s *Service) ReplaceBookFileStorage(ctx context.Context, bookID, fileID uuid.UUID, sha256Hex, storageKey string, sizeBytes int64) (BookFile, error) {
	sha := strings.ToLower(sanitizeText(sha256Hex))
	key := sanitizeText(storageKey)
	if sha == "" || key == "" || sizeBytes <= 0 {
		return BookFile{}, fmt.Errorf("%w: sha256, storage_key, and positive size_bytes are required", ErrInvalidInput)
	}

	row, err := s.queries.UpdateBookFileStorage(ctx, db.UpdateBookFileStorageParams{
		ID:         fileID,
		BookID:     bookID,
		Sha256:     sha,
		SizeBytes:  sizeBytes,
		StorageKey: key,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return BookFile{}, ErrNotFound
		}
		return BookFile{}, mapCatalogDBError("update book file storage", err)
	}
	return mapBookFile(row), nil
}

// FindFileBySHA256 looks up an already-ingested file and its parent book by SHA-256 hash.
func (s *Service) FindFileBySHA256(ctx context.Context, sha256Hex string) (Book, BookFile, error) {
	fileRow, err := s.queries.GetBookFileBySHA256(ctx, strings.ToLower(strings.TrimSpace(sha256Hex)))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Book{}, BookFile{}, ErrNotFound
		}
		return Book{}, BookFile{}, fmt.Errorf("catalog: find file by sha256: %w", err)
	}

	book, err := s.GetBook(ctx, fileRow.BookID)
	if err != nil {
		return Book{}, BookFile{}, err
	}
	return book, mapBookFile(fileRow), nil
}

// FindCandidateBooks returns deduplicated, hydrated books matching any of the provided normalized
// ISBN-10s, ISBN-13s, or normalized titles.
func (s *Service) FindCandidateBooks(ctx context.Context, q CandidateBookQuery) ([]Book, error) {
	isbn10s := normalizeUniqueStrings(q.ISBN10s)
	isbn13s := normalizeUniqueStrings(q.ISBN13s)
	titles := normalizeUniqueStrings(q.NormalizedTitles)

	if len(isbn10s) == 0 && len(isbn13s) == 0 && len(titles) == 0 {
		return []Book{}, nil
	}

	seen := make(map[uuid.UUID]struct{})
	var rows []db.Book

	if len(isbn10s) > 0 || len(isbn13s) > 0 {
		isbnRows, err := s.queries.FindBooksByISBNs(ctx, db.FindBooksByISBNsParams{
			Isbn10s: isbn10s,
			Isbn13s: isbn13s,
		})
		if err != nil {
			return nil, fmt.Errorf("catalog: find candidate books by isbn: %w", err)
		}
		for _, row := range isbnRows {
			if _, ok := seen[row.ID]; !ok {
				seen[row.ID] = struct{}{}
				rows = append(rows, row)
			}
		}
	}

	if len(titles) > 0 {
		titleRows, err := s.queries.FindBooksByNormalizedTitles(ctx, titles)
		if err != nil {
			return nil, fmt.Errorf("catalog: find candidate books by title: %w", err)
		}
		for _, row := range titleRows {
			if _, ok := seen[row.ID]; !ok {
				seen[row.ID] = struct{}{}
				rows = append(rows, row)
			}
		}
	}

	books := make([]Book, 0, len(rows))
	for _, row := range rows {
		book, err := s.hydrateBook(ctx, s.queries, row)
		if err != nil {
			return nil, err
		}
		books = append(books, book)
	}
	return books, nil
}

// CreateBookFromIngest atomically creates a book, its file record, authors, and tags.
func (s *Service) CreateBookFromIngest(ctx context.Context, in IngestBookInput) (Book, BookFile, error) {
	title := sanitizeText(in.Title)
	if title == "" {
		return Book{}, BookFile{}, fmt.Errorf("%w: title is required", ErrInvalidInput)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Book{}, BookFile{}, fmt.Errorf("catalog: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := db.New(tx)

	bookRow, err := q.CreateBook(ctx, db.CreateBookParams{
		Title:         title,
		Subtitle:      trimOptional(in.Subtitle),
		SortTitle:     SortTitle(title),
		Description:   trimOptional(in.Description),
		Publisher:     trimOptional(in.Publisher),
		PublishedDate: trimOptional(in.PublishedDate),
		Language:      trimOptional(in.Language),
		Isbn10:        trimOptional(in.ISBN10),
		Isbn13:        trimOptional(in.ISBN13),
		CoverPath:     trimOptional(in.CoverPath),
	})
	if err != nil {
		return Book{}, BookFile{}, fmt.Errorf("catalog: create book: %w", err)
	}

	fileRow, err := q.CreateBookFile(ctx, db.CreateBookFileParams{
		BookID:           bookRow.ID,
		Sha256:           strings.ToLower(sanitizeText(in.SHA256)),
		Format:           strings.ToLower(sanitizeText(in.Format)),
		MimeType:         sanitizeText(in.MimeType),
		SizeBytes:        in.SizeBytes,
		OriginalFilename: sanitizeText(in.OriginalFilename),
		StorageKey:       sanitizeText(in.StorageKey),
		PageCount:        in.PageCount,
	})
	if err != nil {
		return Book{}, BookFile{}, fmt.Errorf("catalog: create book file: %w", err)
	}

	if err := attachAuthors(ctx, q, bookRow.ID, in.Authors); err != nil {
		return Book{}, BookFile{}, err
	}
	if err := attachTags(ctx, q, bookRow.ID, in.Tags); err != nil {
		return Book{}, BookFile{}, err
	}

	book, err := s.hydrateBook(ctx, q, bookRow)
	if err != nil {
		return Book{}, BookFile{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Book{}, BookFile{}, fmt.Errorf("catalog: commit tx: %w", err)
	}

	return book, mapBookFile(fileRow), nil
}

// UpdateBook applies user-authoritative metadata edits to an existing book.
func (s *Service) UpdateBook(ctx context.Context, id uuid.UUID, in UpdateBookInput) (Book, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Book{}, fmt.Errorf("catalog: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := db.New(tx)

	existing, err := q.GetBookByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Book{}, ErrNotFound
		}
		return Book{}, fmt.Errorf("catalog: get book for update: %w", err)
	}

	title := existing.Title
	sortTitle := existing.SortTitle
	if in.Title != nil {
		trimmed := sanitizeText(*in.Title)
		if trimmed == "" {
			return Book{}, fmt.Errorf("%w: title cannot be empty", ErrInvalidInput)
		}
		title = trimmed
		if in.SortTitle == nil {
			sortTitle = SortTitle(title)
		}
	}
	if in.SortTitle != nil {
		trimmed := sanitizeText(*in.SortTitle)
		if trimmed == "" {
			return Book{}, fmt.Errorf("%w: sort_title cannot be empty", ErrInvalidInput)
		}
		sortTitle = trimmed
	}

	seriesID := existing.SeriesID
	seriesIndex := existing.SeriesIndex
	if in.ClearSeries {
		seriesID = nil
		seriesIndex = pgtype.Numeric{}
	} else {
		if in.SeriesID != nil {
			seriesID = in.SeriesID
		}
		if in.SeriesIndex != nil {
			num, err := floatToNumeric(*in.SeriesIndex)
			if err != nil {
				return Book{}, fmt.Errorf("%w: invalid series_index", ErrInvalidInput)
			}
			seriesIndex = num
		}
	}

	updatedRow, err := q.UpdateBook(ctx, db.UpdateBookParams{
		ID:            id,
		Title:         title,
		Subtitle:      coalesceOptional(in.Subtitle, existing.Subtitle),
		SortTitle:     sortTitle,
		Description:   coalesceOptional(in.Description, existing.Description),
		Publisher:     coalesceOptional(in.Publisher, existing.Publisher),
		PublishedDate: coalesceOptional(in.PublishedDate, existing.PublishedDate),
		Language:      coalesceOptional(in.Language, existing.Language),
		Isbn10:        coalesceOptional(in.ISBN10, existing.Isbn10),
		Isbn13:        coalesceOptional(in.ISBN13, existing.Isbn13),
		SeriesID:      seriesID,
		SeriesIndex:   seriesIndex,
		CoverPath:     existing.CoverPath,
	})
	if err != nil {
		return Book{}, mapCatalogDBError("update book", err)
	}

	if in.Authors != nil {
		if err := q.ClearBookAuthors(ctx, id); err != nil {
			return Book{}, fmt.Errorf("catalog: clear book authors: %w", err)
		}
		if err := attachAuthors(ctx, q, id, *in.Authors); err != nil {
			return Book{}, err
		}
	}

	if in.Tags != nil {
		if err := q.ClearBookTags(ctx, id); err != nil {
			return Book{}, fmt.Errorf("catalog: clear book tags: %w", err)
		}
		if err := attachTags(ctx, q, id, *in.Tags); err != nil {
			return Book{}, err
		}
	}

	book, err := s.hydrateBook(ctx, q, updatedRow)
	if err != nil {
		return Book{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Book{}, fmt.Errorf("catalog: commit update tx: %w", err)
	}

	return book, nil
}

// DeleteBook removes a book record from the catalog (originals on disk are never mutated).
func (s *Service) DeleteBook(ctx context.Context, id uuid.UUID) error {
	rows, err := s.queries.DeleteBook(ctx, id)
	if err != nil {
		return fmt.Errorf("catalog: delete book: %w", err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

// SetBookCover updates a book's derived cover_path and returns the hydrated book.
func (s *Service) SetBookCover(ctx context.Context, id uuid.UUID, coverPath string) (Book, error) {
	trimmed := sanitizeText(coverPath)
	if trimmed == "" {
		return Book{}, fmt.Errorf("%w: cover path is required", ErrInvalidInput)
	}

	row, err := s.queries.UpdateBookCoverPath(ctx, db.UpdateBookCoverPathParams{
		ID:        id,
		CoverPath: &trimmed,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Book{}, ErrNotFound
		}
		return Book{}, fmt.Errorf("catalog: update book cover path: %w", err)
	}
	return s.hydrateBook(ctx, s.queries, row)
}

func (s *Service) hydrateBook(ctx context.Context, q *db.Queries, row db.Book) (Book, error) {
	authorRows, err := q.ListBookAuthors(ctx, row.ID)
	if err != nil {
		return Book{}, fmt.Errorf("catalog: list book authors: %w", err)
	}
	authors := make([]Author, 0, len(authorRows))
	for _, a := range authorRows {
		authors = append(authors, Author{
			ID:       a.ID,
			Name:     a.Name,
			SortName: a.SortName,
			Role:     a.Role,
		})
	}

	tags, err := q.ListBookTags(ctx, row.ID)
	if err != nil {
		return Book{}, fmt.Errorf("catalog: list book tags: %w", err)
	}
	if tags == nil {
		tags = []string{}
	}

	fileRows, err := q.ListBookFiles(ctx, row.ID)
	if err != nil {
		return Book{}, fmt.Errorf("catalog: list book files: %w", err)
	}
	files := make([]BookFile, 0, len(fileRows))
	for _, f := range fileRows {
		files = append(files, mapBookFile(f))
	}

	var seriesSummary *SeriesSummary
	if row.SeriesID != nil {
		sRow, err := q.GetSeriesByID(ctx, *row.SeriesID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return Book{}, fmt.Errorf("catalog: get book series: %w", err)
		}
		if err == nil {
			seriesSummary = &SeriesSummary{
				ID:       sRow.ID,
				Name:     sRow.Name,
				SortName: sRow.SortName,
			}
		}
	}

	return Book{
		ID:            row.ID,
		Title:         row.Title,
		Subtitle:      row.Subtitle,
		SortTitle:     row.SortTitle,
		Description:   row.Description,
		Publisher:     row.Publisher,
		PublishedDate: row.PublishedDate,
		Language:      row.Language,
		ISBN10:        row.Isbn10,
		ISBN13:        row.Isbn13,
		Series:        seriesSummary,
		SeriesIndex:   numericToFloatPtr(row.SeriesIndex),
		HasCover:      row.CoverPath != nil && *row.CoverPath != "",
		CoverPath:     row.CoverPath,
		Authors:       authors,
		Tags:          tags,
		Files:         files,
		CreatedAt:     row.CreatedAt,
		UpdatedAt:     row.UpdatedAt,
	}, nil
}

func attachAuthors(ctx context.Context, q *db.Queries, bookID uuid.UUID, names []string) error {
	for i, raw := range names {
		name := sanitizeText(raw)
		if name == "" {
			continue
		}

		author, err := q.FindAuthorByName(ctx, name)
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("catalog: find author %q: %w", name, err)
			}
			author, err = q.CreateAuthor(ctx, db.CreateAuthorParams{
				Name:     name,
				SortName: SortAuthorName(name),
			})
			if err != nil {
				return fmt.Errorf("catalog: create author %q: %w", name, err)
			}
		}

		if err := q.AddBookAuthor(ctx, db.AddBookAuthorParams{
			BookID:   bookID,
			AuthorID: author.ID,
			Role:     "author",
			Position: int16(i),
		}); err != nil {
			return fmt.Errorf("catalog: attach author %q: %w", name, err)
		}
	}
	return nil
}

func attachTags(ctx context.Context, q *db.Queries, bookID uuid.UUID, rawTags []string) error {
	for _, raw := range rawTags {
		name := strings.ToLower(sanitizeText(raw))
		if name == "" {
			continue
		}
		tag, err := q.UpsertTag(ctx, name)
		if err != nil {
			return fmt.Errorf("catalog: upsert tag %q: %w", name, err)
		}
		if err := q.AddBookTag(ctx, db.AddBookTagParams{
			BookID: bookID,
			TagID:  tag.ID,
		}); err != nil {
			return fmt.Errorf("catalog: attach tag %q: %w", name, err)
		}
	}
	return nil
}

func mapBookFile(row db.BookFile) BookFile {
	return BookFile{
		ID:               row.ID,
		BookID:           row.BookID,
		SHA256:           strings.TrimSpace(row.Sha256),
		Format:           row.Format,
		MimeType:         row.MimeType,
		SizeBytes:        row.SizeBytes,
		OriginalFilename: row.OriginalFilename,
		StorageKey:       row.StorageKey,
		PageCount:        row.PageCount,
		CreatedAt:        row.CreatedAt,
	}
}

// SortTitle computes a sortable title by moving leading English articles ("The ", "A ", "An ").
func SortTitle(title string) string {
	trimmed := strings.TrimSpace(title)
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{"the ", "a ", "an "} {
		if strings.HasPrefix(lower, prefix) && len(trimmed) > len(prefix) {
			return strings.TrimSpace(trimmed[len(prefix):])
		}
	}
	return trimmed
}

// SortAuthorName converts "First Last" to "Last, First" when no comma is already present.
func SortAuthorName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || strings.Contains(trimmed, ",") {
		return trimmed
	}
	parts := strings.Fields(trimmed)
	if len(parts) < 2 {
		return trimmed
	}
	last := parts[len(parts)-1]
	rest := strings.Join(parts[:len(parts)-1], " ")
	return last + ", " + rest
}

// sanitizeText removes NUL bytes and invalid UTF-8 sequences that PostgreSQL TEXT columns reject,
// then trims surrounding whitespace.
func sanitizeText(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	return strings.TrimSpace(s)
}

func trimOptional(s *string) *string {
	if s == nil {
		return nil
	}
	trimmed := sanitizeText(*s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func coalesceOptional(override, existing *string) *string {
	if override == nil {
		return existing
	}
	return trimOptional(override)
}

func normalizeUniqueStrings(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, raw := range items {
		cleaned := sanitizeText(raw)
		if cleaned == "" {
			continue
		}
		if _, exists := seen[cleaned]; exists {
			continue
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
	}
	return out
}
