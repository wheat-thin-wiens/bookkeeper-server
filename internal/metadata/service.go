package metadata

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"bookkeeper-server/internal/catalog"
)

const (
	defaultProviderLimit = 5
	maxProviderLimit     = 20
	providerTimeout      = 8 * time.Second
)

// BookLookup fetches a catalog book by ID through the catalog domain service.
type BookLookup interface {
	GetBook(ctx context.Context, id uuid.UUID) (catalog.Book, error)
}

// Service fans out metadata lookups across configured external providers and aggregates suggestions.
// It never mutates catalog records.
type Service struct {
	providers []Provider
	books     BookLookup
}

// NewService creates a metadata Service with the given providers and optional catalog BookLookup.
func NewService(books BookLookup, providers ...Provider) *Service {
	return &Service{
		providers: providers,
		books:     books,
	}
}

// Search queries all configured providers concurrently and returns aggregated suggestions.
// Partial provider failures are surfaced in Warnings without failing the entire lookup.
func (s *Service) Search(ctx context.Context, q Query) (SearchResult, error) {
	q.ISBN = strings.TrimSpace(q.ISBN)
	q.Title = strings.TrimSpace(q.Title)
	q.Author = strings.TrimSpace(q.Author)
	if q.ISBN == "" && q.Title == "" && q.Author == "" {
		return SearchResult{}, ErrInvalidQuery
	}
	if q.Limit <= 0 {
		q.Limit = defaultProviderLimit
	}
	if q.Limit > maxProviderLimit {
		q.Limit = maxProviderLimit
	}

	type providerResult struct {
		items []Suggestion
		warn  string
	}

	results := make([]providerResult, len(s.providers))
	var wg sync.WaitGroup

	for i, p := range s.providers {
		wg.Add(1)
		go func(idx int, prov Provider) {
			defer wg.Done()
			pCtx, cancel := context.WithTimeout(ctx, providerTimeout)
			defer cancel()

			items, err := prov.Search(pCtx, q)
			if err != nil {
				results[idx] = providerResult{
					warn: fmt.Sprintf("%s: %v", prov.Name(), err),
				}
				return
			}
			results[idx] = providerResult{items: items}
		}(i, p)
	}
	wg.Wait()

	out := SearchResult{
		Items: []Suggestion{},
	}
	for _, r := range results {
		if r.warn != "" {
			out.Warnings = append(out.Warnings, r.warn)
			continue
		}
		out.Items = append(out.Items, r.items...)
	}

	return out, nil
}

// SuggestForBook looks up external metadata suggestions for an existing catalog book
// using its ISBN (when present) or title + primary author.
func (s *Service) SuggestForBook(ctx context.Context, bookID uuid.UUID) (SearchResult, error) {
	if s.books == nil {
		return SearchResult{}, fmt.Errorf("metadata: book lookup not configured")
	}

	book, err := s.books.GetBook(ctx, bookID)
	if err != nil {
		return SearchResult{}, err
	}

	q := Query{
		Title: book.Title,
		Limit: defaultProviderLimit,
	}
	if book.ISBN13 != nil && *book.ISBN13 != "" {
		q.ISBN = *book.ISBN13
	} else if book.ISBN10 != nil && *book.ISBN10 != "" {
		q.ISBN = *book.ISBN10
	}
	if len(book.Authors) > 0 {
		q.Author = book.Authors[0].Name
	}

	return s.Search(ctx, q)
}
