package search

import (
	"errors"

	"bookkeeper-server/internal/catalog"
)

// ErrInvalidQuery is returned when a search query is empty or exceeds the maximum allowed length.
var ErrInvalidQuery = errors.New("search: invalid query")

// Params controls full-text search execution and pagination.
type Params struct {
	Query  string
	Limit  int32
	Offset int32
}

// Hit pairs a matching catalog book with its PostgreSQL full-text relevance rank.
type Hit struct {
	Book catalog.Book `json:"book"`
	Rank float32      `json:"rank"`
}

// Result holds a paginated page of ranked search hits.
type Result struct {
	Items  []Hit  `json:"items"`
	Total  int64  `json:"total"`
	Limit  int32  `json:"limit"`
	Offset int32  `json:"offset"`
	Query  string `json:"query"`
}
