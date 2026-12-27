package search

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeParams(t *testing.T) {
	q, limit, offset, err := normalizeParams(Params{Query: "  distributed systems  "})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if q != "distributed systems" || limit != defaultLimit || offset != 0 {
		t.Errorf("got (%q, %d, %d), want (\"distributed systems\", %d, 0)", q, limit, offset, defaultLimit)
	}

	_, limit, offset, err = normalizeParams(Params{Query: "go", Limit: 500, Offset: -5})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if limit != maxLimit || offset != 0 {
		t.Errorf("got limit=%d offset=%d, want %d/0", limit, offset, maxLimit)
	}

	if _, _, _, err := normalizeParams(Params{Query: "   "}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("empty query error = %v, want ErrInvalidQuery", err)
	}
	if _, _, _, err := normalizeParams(Params{Query: strings.Repeat("a", maxQueryLength+1)}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("oversized query error = %v, want ErrInvalidQuery", err)
	}
}
