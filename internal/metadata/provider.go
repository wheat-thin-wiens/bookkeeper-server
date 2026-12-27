package metadata

import (
	"context"
	"errors"
	"strings"
)

// ErrInvalidQuery is returned when a metadata lookup has no ISBN, title, or author.
var ErrInvalidQuery = errors.New("metadata: at least one of isbn, title, or author is required")

// Query specifies lookup criteria for external metadata providers.
type Query struct {
	ISBN   string
	Title  string
	Author string
	Limit  int
}

// Suggestion is a candidate metadata match returned by an external provider.
// Suggestions are read-only and never auto-overwrite user-authored book metadata.
type Suggestion struct {
	Provider      string   `json:"provider"`
	ExternalID    string   `json:"external_id"`
	Title         string   `json:"title"`
	Subtitle      *string  `json:"subtitle,omitempty"`
	Authors       []string `json:"authors"`
	Description   *string  `json:"description,omitempty"`
	Publisher     *string  `json:"publisher,omitempty"`
	PublishedDate *string  `json:"published_date,omitempty"`
	Language      *string  `json:"language,omitempty"`
	ISBN10        *string  `json:"isbn_10,omitempty"`
	ISBN13        *string  `json:"isbn_13,omitempty"`
	Tags          []string `json:"tags"`
	PageCount     *int     `json:"page_count,omitempty"`
	CoverURL      *string  `json:"cover_url,omitempty"`
}

// SearchResult aggregates suggestions across all configured external providers.
type SearchResult struct {
	Items    []Suggestion `json:"items"`
	Warnings []string     `json:"warnings,omitempty"`
}

// Provider is the common interface implemented by external metadata sources (e.g. Open Library, Google Books).
type Provider interface {
	Name() string
	Search(ctx context.Context, q Query) ([]Suggestion, error)
}

func normalizeISBNs(candidates []string) (isbn10, isbn13 *string) {
	for _, raw := range candidates {
		var digits strings.Builder
		for _, r := range strings.ToUpper(raw) {
			if (r >= '0' && r <= '9') || r == 'X' {
				digits.WriteRune(r)
			}
		}
		s := digits.String()
		switch len(s) {
		case 10:
			if isbn10 == nil {
				v := s
				isbn10 = &v
			}
		case 13:
			if isbn13 == nil {
				v := s
				isbn13 = &v
			}
		}
	}
	return isbn10, isbn13
}

func ptrIfNonEmpty(s string) *string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}
