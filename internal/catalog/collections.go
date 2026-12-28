package catalog

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"bookkeeper-server/internal/db"
)

// ListAuthors returns all authors with book counts ordered by sort_name.
func (s *Service) ListAuthors(ctx context.Context) ([]AuthorSummary, error) {
	rows, err := s.queries.ListAuthors(ctx)
	if err != nil {
		return nil, fmt.Errorf("catalog: list authors: %w", err)
	}
	items := make([]AuthorSummary, 0, len(rows))
	for _, r := range rows {
		items = append(items, AuthorSummary{
			ID:        r.ID,
			Name:      r.Name,
			SortName:  r.SortName,
			BookCount: r.BookCount,
			CreatedAt: r.CreatedAt,
		})
	}
	return items, nil
}

// ListAuthorBooks returns all books attributed to a specific author.
func (s *Service) ListAuthorBooks(ctx context.Context, authorID uuid.UUID) ([]Book, error) {
	if _, err := s.queries.GetAuthorByID(ctx, authorID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("catalog: get author: %w", err)
	}
	rows, err := s.queries.ListBooksByAuthor(ctx, authorID)
	if err != nil {
		return nil, fmt.Errorf("catalog: list author books: %w", err)
	}
	return s.hydrateBooks(ctx, rows)
}

// ListTags returns all tags with book counts ordered alphabetically.
func (s *Service) ListTags(ctx context.Context) ([]TagSummary, error) {
	rows, err := s.queries.ListTags(ctx)
	if err != nil {
		return nil, fmt.Errorf("catalog: list tags: %w", err)
	}
	items := make([]TagSummary, 0, len(rows))
	for _, r := range rows {
		items = append(items, TagSummary{
			ID:        r.ID,
			Name:      r.Name,
			BookCount: r.BookCount,
			CreatedAt: r.CreatedAt,
		})
	}
	return items, nil
}

// ListTagBooks returns all books carrying a specific tag.
func (s *Service) ListTagBooks(ctx context.Context, tagID uuid.UUID) ([]Book, error) {
	if _, err := s.queries.GetTagByID(ctx, tagID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("catalog: get tag: %w", err)
	}
	rows, err := s.queries.ListBooksByTag(ctx, tagID)
	if err != nil {
		return nil, fmt.Errorf("catalog: list tag books: %w", err)
	}
	return s.hydrateBooks(ctx, rows)
}

// ListSeries returns all series with book counts ordered by sort_name.
func (s *Service) ListSeries(ctx context.Context) ([]Series, error) {
	rows, err := s.queries.ListSeries(ctx)
	if err != nil {
		return nil, fmt.Errorf("catalog: list series: %w", err)
	}
	items := make([]Series, 0, len(rows))
	for _, r := range rows {
		items = append(items, Series{
			ID:        r.ID,
			Name:      r.Name,
			SortName:  r.SortName,
			BookCount: r.BookCount,
			CreatedAt: r.CreatedAt,
		})
	}
	return items, nil
}

// GetSeries returns a series and its ordered books.
func (s *Service) GetSeries(ctx context.Context, seriesID uuid.UUID) (SeriesDetail, error) {
	row, err := s.queries.GetSeriesByID(ctx, seriesID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SeriesDetail{}, ErrNotFound
		}
		return SeriesDetail{}, fmt.Errorf("catalog: get series: %w", err)
	}
	bookRows, err := s.queries.ListBooksBySeries(ctx, &seriesID)
	if err != nil {
		return SeriesDetail{}, fmt.Errorf("catalog: list series books: %w", err)
	}
	books, err := s.hydrateBooks(ctx, bookRows)
	if err != nil {
		return SeriesDetail{}, err
	}
	return SeriesDetail{
		Series: Series{
			ID:        row.ID,
			Name:      row.Name,
			SortName:  row.SortName,
			BookCount: int64(len(books)),
			CreatedAt: row.CreatedAt,
		},
		Books: books,
	}, nil
}

// CreateSeries creates a new book series.
func (s *Service) CreateSeries(ctx context.Context, in CreateSeriesInput) (Series, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Series{}, fmt.Errorf("%w: series name is required", ErrInvalidInput)
	}
	sortName := SortTitle(name)
	if in.SortName != nil && strings.TrimSpace(*in.SortName) != "" {
		sortName = strings.TrimSpace(*in.SortName)
	}

	row, err := s.queries.CreateSeries(ctx, db.CreateSeriesParams{
		Name:     name,
		SortName: sortName,
	})
	if err != nil {
		return Series{}, mapCatalogDBError("create series", err)
	}
	return Series{
		ID:        row.ID,
		Name:      row.Name,
		SortName:  row.SortName,
		BookCount: 0,
		CreatedAt: row.CreatedAt,
	}, nil
}

// UpdateSeries renames a book series.
func (s *Service) UpdateSeries(ctx context.Context, seriesID uuid.UUID, in UpdateSeriesInput) (Series, error) {
	existing, err := s.queries.GetSeriesByID(ctx, seriesID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Series{}, ErrNotFound
		}
		return Series{}, fmt.Errorf("catalog: get series for update: %w", err)
	}

	name := existing.Name
	sortName := existing.SortName
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" {
			return Series{}, fmt.Errorf("%w: series name cannot be empty", ErrInvalidInput)
		}
		name = trimmed
		if in.SortName == nil {
			sortName = SortTitle(name)
		}
	}
	if in.SortName != nil {
		trimmed := strings.TrimSpace(*in.SortName)
		if trimmed == "" {
			return Series{}, fmt.Errorf("%w: sort_name cannot be empty", ErrInvalidInput)
		}
		sortName = trimmed
	}

	row, err := s.queries.UpdateSeries(ctx, db.UpdateSeriesParams{
		ID:       seriesID,
		Name:     name,
		SortName: sortName,
	})
	if err != nil {
		return Series{}, mapCatalogDBError("update series", err)
	}

	bookRows, err := s.queries.ListBooksBySeries(ctx, &seriesID)
	if err != nil {
		return Series{}, fmt.Errorf("catalog: count series books: %w", err)
	}

	return Series{
		ID:        row.ID,
		Name:      row.Name,
		SortName:  row.SortName,
		BookCount: int64(len(bookRows)),
		CreatedAt: row.CreatedAt,
	}, nil
}

// DeleteSeries deletes a series (books in the series remain in the catalog with series_id set to NULL).
func (s *Service) DeleteSeries(ctx context.Context, seriesID uuid.UUID) error {
	rows, err := s.queries.DeleteSeries(ctx, seriesID)
	if err != nil {
		return fmt.Errorf("catalog: delete series: %w", err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

// ListShelves returns all shelves owned by userID with book counts.
func (s *Service) ListShelves(ctx context.Context, userID uuid.UUID) ([]Shelf, error) {
	rows, err := s.queries.ListUserShelves(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("catalog: list shelves: %w", err)
	}
	items := make([]Shelf, 0, len(rows))
	for _, r := range rows {
		items = append(items, Shelf{
			ID:          r.ID,
			UserID:      r.UserID,
			Name:        r.Name,
			Description: r.Description,
			BookCount:   r.BookCount,
			CreatedAt:   r.CreatedAt,
			UpdatedAt:   r.UpdatedAt,
		})
	}
	return items, nil
}

// GetShelf returns a user's shelf and all books on it.
func (s *Service) GetShelf(ctx context.Context, userID, shelfID uuid.UUID) (ShelfDetail, error) {
	row, err := s.queries.GetUserShelfByID(ctx, db.GetUserShelfByIDParams{
		ID:     shelfID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ShelfDetail{}, ErrNotFound
		}
		return ShelfDetail{}, fmt.Errorf("catalog: get shelf: %w", err)
	}
	bookRows, err := s.queries.ListBooksInShelf(ctx, shelfID)
	if err != nil {
		return ShelfDetail{}, fmt.Errorf("catalog: list shelf books: %w", err)
	}
	books, err := s.hydrateBooks(ctx, bookRows)
	if err != nil {
		return ShelfDetail{}, err
	}
	return ShelfDetail{
		Shelf: Shelf{
			ID:          row.ID,
			UserID:      row.UserID,
			Name:        row.Name,
			Description: row.Description,
			BookCount:   int64(len(books)),
			CreatedAt:   row.CreatedAt,
			UpdatedAt:   row.UpdatedAt,
		},
		Books: books,
	}, nil
}

// CreateShelf creates a new user-owned shelf.
func (s *Service) CreateShelf(ctx context.Context, userID uuid.UUID, in CreateShelfInput) (Shelf, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Shelf{}, fmt.Errorf("%w: shelf name is required", ErrInvalidInput)
	}

	row, err := s.queries.CreateShelf(ctx, db.CreateShelfParams{
		UserID:      userID,
		Name:        name,
		Description: trimOptional(in.Description),
	})
	if err != nil {
		return Shelf{}, mapCatalogDBError("create shelf", err)
	}
	return Shelf{
		ID:          row.ID,
		UserID:      row.UserID,
		Name:        row.Name,
		Description: row.Description,
		BookCount:   0,
		CreatedAt:   row.CreatedAt,
		UpdatedAt:   row.UpdatedAt,
	}, nil
}

// UpdateShelf updates a user-owned shelf's name or description.
func (s *Service) UpdateShelf(ctx context.Context, userID, shelfID uuid.UUID, in UpdateShelfInput) (Shelf, error) {
	existing, err := s.queries.GetUserShelfByID(ctx, db.GetUserShelfByIDParams{
		ID:     shelfID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Shelf{}, ErrNotFound
		}
		return Shelf{}, fmt.Errorf("catalog: get shelf for update: %w", err)
	}

	name := existing.Name
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" {
			return Shelf{}, fmt.Errorf("%w: shelf name cannot be empty", ErrInvalidInput)
		}
		name = trimmed
	}

	row, err := s.queries.UpdateShelf(ctx, db.UpdateShelfParams{
		ID:          shelfID,
		UserID:      userID,
		Name:        name,
		Description: coalesceOptional(in.Description, existing.Description),
	})
	if err != nil {
		return Shelf{}, mapCatalogDBError("update shelf", err)
	}

	bookRows, err := s.queries.ListBooksInShelf(ctx, shelfID)
	if err != nil {
		return Shelf{}, fmt.Errorf("catalog: count shelf books: %w", err)
	}

	return Shelf{
		ID:          row.ID,
		UserID:      row.UserID,
		Name:        row.Name,
		Description: row.Description,
		BookCount:   int64(len(bookRows)),
		CreatedAt:   row.CreatedAt,
		UpdatedAt:   row.UpdatedAt,
	}, nil
}

// DeleteShelf deletes a user-owned shelf without deleting any books.
func (s *Service) DeleteShelf(ctx context.Context, userID, shelfID uuid.UUID) error {
	rows, err := s.queries.DeleteShelf(ctx, db.DeleteShelfParams{
		ID:     shelfID,
		UserID: userID,
	})
	if err != nil {
		return fmt.Errorf("catalog: delete shelf: %w", err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

// AddBookToShelf adds a book to a user-owned shelf (idempotent).
func (s *Service) AddBookToShelf(ctx context.Context, userID, shelfID, bookID uuid.UUID) error {
	if _, err := s.queries.GetUserShelfByID(ctx, db.GetUserShelfByIDParams{
		ID:     shelfID,
		UserID: userID,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("catalog: check shelf ownership: %w", err)
	}

	if err := s.queries.AddBookToShelf(ctx, db.AddBookToShelfParams{
		ShelfID:  shelfID,
		BookID:   bookID,
		Position: 0,
	}); err != nil {
		return mapCatalogDBError("add book to shelf", err)
	}
	return nil
}

// RemoveBookFromShelf removes a book from a user-owned shelf.
func (s *Service) RemoveBookFromShelf(ctx context.Context, userID, shelfID, bookID uuid.UUID) error {
	if _, err := s.queries.GetUserShelfByID(ctx, db.GetUserShelfByIDParams{
		ID:     shelfID,
		UserID: userID,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("catalog: check shelf ownership: %w", err)
	}

	rows, err := s.queries.RemoveBookFromShelf(ctx, db.RemoveBookFromShelfParams{
		ShelfID: shelfID,
		BookID:  bookID,
	})
	if err != nil {
		return fmt.Errorf("catalog: remove book from shelf: %w", err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

// ListBookShelves returns all shelves owned by userID that contain bookID.
func (s *Service) ListBookShelves(ctx context.Context, userID, bookID uuid.UUID) ([]Shelf, error) {
	rows, err := s.queries.ListBookShelvesForUser(ctx, db.ListBookShelvesForUserParams{
		UserID: userID,
		BookID: bookID,
	})
	if err != nil {
		return nil, fmt.Errorf("catalog: list book shelves: %w", err)
	}
	items := make([]Shelf, 0, len(rows))
	for _, r := range rows {
		items = append(items, Shelf{
			ID:          r.ID,
			UserID:      r.UserID,
			Name:        r.Name,
			Description: r.Description,
			BookCount:   r.BookCount,
			CreatedAt:   r.CreatedAt,
			UpdatedAt:   r.UpdatedAt,
		})
	}
	return items, nil
}

func (s *Service) hydrateBooks(ctx context.Context, rows []db.Book) ([]Book, error) {
	items := make([]Book, 0, len(rows))
	for _, row := range rows {
		b, err := s.hydrateBook(ctx, s.queries, row)
		if err != nil {
			return nil, err
		}
		items = append(items, b)
	}
	return items, nil
}

func floatToNumeric(v float64) (pgtype.Numeric, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return pgtype.Numeric{}, errors.New("non-finite float")
	}
	var n pgtype.Numeric
	if err := n.Scan(fmt.Sprintf("%.2f", v)); err != nil {
		return pgtype.Numeric{}, err
	}
	return n, nil
}

func numericToFloatPtr(n pgtype.Numeric) *float64 {
	if !n.Valid {
		return nil
	}
	f, err := n.Float64Value()
	if err != nil || !f.Valid {
		return nil
	}
	v := f.Float64
	return &v
}

func mapCatalogDBError(op string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case pgUniqueViolation:
			return ErrConflict
		case pgForeignKeyError:
			return ErrNotFound
		}
	}
	return fmt.Errorf("catalog: %s: %w", op, err)
}
