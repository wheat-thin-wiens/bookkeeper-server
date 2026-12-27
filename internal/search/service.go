package search

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/db"
)

const (
	defaultLimit   int32 = 24
	maxLimit       int32 = 100
	maxQueryLength       = 256
)

// BookLoader hydrates full catalog books by ID through the catalog domain service.
type BookLoader interface {
	GetBook(ctx context.Context, id uuid.UUID) (catalog.Book, error)
}

// Service executes PostgreSQL tsvector full-text searches across the library.
type Service struct {
	queries *db.Queries
	books   BookLoader
}

// NewService constructs a search Service backed by PostgreSQL and a catalog BookLoader.
func NewService(pool *pgxpool.Pool, books BookLoader) *Service {
	return &Service{
		queries: db.New(pool),
		books:   books,
	}
}

// Search runs a ranked full-text search across titles, subtitles, authors, series, tags, ISBNs, and descriptions.
func (s *Service) Search(ctx context.Context, params Params) (Result, error) {
	query, limit, offset, err := normalizeParams(params)
	if err != nil {
		return Result{}, err
	}

	total, err := s.queries.CountSearchBooks(ctx, query)
	if err != nil {
		return Result{}, fmt.Errorf("search: count books: %w", err)
	}

	if total == 0 {
		return Result{
			Items:  []Hit{},
			Total:  0,
			Limit:  limit,
			Offset: offset,
			Query:  query,
		}, nil
	}

	rows, err := s.queries.SearchBooks(ctx, db.SearchBooksParams{
		Query:      query,
		PageLimit:  limit,
		PageOffset: offset,
	})
	if err != nil {
		return Result{}, fmt.Errorf("search: query books: %w", err)
	}

	items := make([]Hit, 0, len(rows))
	for _, row := range rows {
		book, err := s.books.GetBook(ctx, row.ID)
		if err != nil {
			if errors.Is(err, catalog.ErrNotFound) {
				continue
			}
			return Result{}, fmt.Errorf("search: hydrate book %s: %w", row.ID, err)
		}
		items = append(items, Hit{
			Book: book,
			Rank: row.Rank,
		})
	}

	return Result{
		Items:  items,
		Total:  total,
		Limit:  limit,
		Offset: offset,
		Query:  query,
	}, nil
}

func normalizeParams(params Params) (query string, limit, offset int32, err error) {
	query = strings.TrimSpace(params.Query)
	if query == "" {
		return "", 0, 0, fmt.Errorf("%w: query cannot be empty", ErrInvalidQuery)
	}
	if len(query) > maxQueryLength {
		return "", 0, 0, fmt.Errorf("%w: query exceeds %d characters", ErrInvalidQuery, maxQueryLength)
	}

	limit = params.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}

	offset = params.Offset
	if offset < 0 {
		offset = 0
	}

	return query, limit, offset, nil
}
