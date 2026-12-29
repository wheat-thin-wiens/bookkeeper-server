package ingest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/metadata"
	"bookkeeper-server/internal/storage"
)

type stubMetadataSearcher struct {
	fn      func(ctx context.Context, q metadata.Query) (metadata.SearchResult, error)
	queries []metadata.Query
}

func (s *stubMetadataSearcher) Search(ctx context.Context, q metadata.Query) (metadata.SearchResult, error) {
	s.queries = append(s.queries, q)
	if s.fn != nil {
		return s.fn(ctx, q)
	}
	return metadata.SearchResult{Items: []metadata.Suggestion{}}, nil
}

func buildCustomTestPDF(t *testing.T, title, author, streamBody string) []byte {
	t.Helper()

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")

	offsets := make([]int, 0, 5)
	writeObj := func(num int, body string) {
		offsets = append(offsets, buf.Len())
		_, _ = fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 400] /Contents 4 0 R >>`)
	writeObj(4, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(streamBody), streamBody))

	infoBody := "<<"
	if title != "" {
		infoBody += fmt.Sprintf(" /Title (%s)", title)
	}
	if author != "" {
		infoBody += fmt.Sprintf(" /Author (%s)", author)
	}
	infoBody += " >>"
	writeObj(5, infoBody)

	xrefOffset := buf.Len()
	_, _ = fmt.Fprintf(&buf, "xref\n0 %d\n", len(offsets)+1)
	buf.WriteString("0000000000 65535 f \n")
	for _, off := range offsets {
		_, _ = fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	_, _ = fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R /Info 5 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefOffset)
	return buf.Bytes()
}

func TestMetadataDuplicateDetectionViaExternalSearchAndForce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	libDir := filepath.Join(dir, "library")
	store, err := storage.NewLocalStore(libDir, filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore(): %v", err)
	}

	cat := newMemCatalog()
	isbn13 := "9780441172719"

	// Simulate an existing book whose metadata was edited in the library after an earlier upload
	// (different bytes/SHA-256 and canonical title/author/ISBN).
	existingBook, _, err := cat.CreateBookFromIngest(ctx, catalog.IngestBookInput{
		Title:            "Dune: Deluxe Edition",
		Authors:          []string{"Frank Herbert"},
		ISBN13:           &isbn13,
		SHA256:           "1111111111111111111111111111111111111111111111111111111111111111",
		Format:           "pdf",
		MimeType:         "application/pdf",
		SizeBytes:        500,
		OriginalFilename: "old-dune.pdf",
		StorageKey:       "11/1111111111111111111111111111111111111111111111111111111111111111.pdf",
	})
	if err != nil {
		t.Fatalf("seed existing book: %v", err)
	}

	searcher := &stubMetadataSearcher{
		fn: func(_ context.Context, q metadata.Query) (metadata.SearchResult, error) {
			return metadata.SearchResult{
				Items: []metadata.Suggestion{
					{
						Provider:   "openlibrary",
						ExternalID: "/works/OL893415W",
						Title:      "Dune",
						Authors:    []string{"Frank Herbert"},
						ISBN13:     &isbn13,
					},
				},
			}, nil
		},
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := NewService(store, cat).WithMetadataSearcher(searcher, logger)

	// Upload a PDF with messy filename/title and no ISBN; external metadata lookup resolves it to Dune (ISBN-13).
	pdfBytes := buildCustomTestPDF(t, "dune_scan_copy", "", "0.1 0.2 0.3 rg 10 10 50 50 re f")
	_, err = svc.Ingest(ctx, "dune_scan_copy.pdf", bytes.NewReader(pdfBytes))
	if err == nil {
		t.Fatal("expected PotentialDuplicateError, got nil")
	}

	var dupErr *PotentialDuplicateError
	if !errors.As(err, &dupErr) {
		t.Fatalf("expected *PotentialDuplicateError, got %T: %v", err, err)
	}
	if len(dupErr.Matches) != 1 {
		t.Fatalf("len(Matches) = %d, want 1", len(dupErr.Matches))
	}
	if dupErr.Matches[0].Book.ID != existingBook.ID {
		t.Errorf("matched Book.ID = %v, want %v", dupErr.Matches[0].Book.ID, existingBook.ID)
	}
	if dupErr.Matches[0].MatchReason != MatchReasonISBN13 {
		t.Errorf("MatchReason = %q, want %q", dupErr.Matches[0].MatchReason, MatchReasonISBN13)
	}
	if dupErr.Matches[0].MatchedSuggestion == nil || dupErr.Matches[0].MatchedSuggestion.Provider != "openlibrary" {
		t.Errorf("MatchedSuggestion = %+v, want openlibrary suggestion", dupErr.Matches[0].MatchedSuggestion)
	}
	if dupErr.ExtractedMetadata.Title != "dune_scan_copy" {
		t.Errorf("ExtractedMetadata.Title = %q, want %q", dupErr.ExtractedMetadata.Title, "dune_scan_copy")
	}
	if cat.created != 1 {
		t.Errorf("catalog created = %d, want 1 (must not persist on conflict)", cat.created)
	}
	if n := countFilesInDir(t, libDir); n != 0 {
		t.Errorf("library dir file count = %d, want 0 (must not write original on conflict)", n)
	}

	// Re-upload with ForceDuplicate=true proceeds and creates the book without overwriting metadata.
	res, err := svc.IngestWithOptions(ctx, "dune_scan_copy.pdf", bytes.NewReader(pdfBytes), IngestOptions{
		ForceDuplicate: true,
	})
	if err != nil {
		t.Fatalf("IngestWithOptions(ForceDuplicate) error = %v", err)
	}
	if res.Duplicate {
		t.Errorf("Duplicate = true, want false")
	}
	if res.Book.Title != "dune_scan_copy" {
		t.Errorf("forced Book.Title = %q, want extracted title %q (external metadata must not auto-overwrite)", res.Book.Title, "dune_scan_copy")
	}
	if cat.created != 2 {
		t.Errorf("catalog created = %d, want 2", cat.created)
	}
	if n := countFilesInDir(t, libDir); n != 1 {
		t.Errorf("library dir file count = %d, want 1", n)
	}
}

func TestMetadataDuplicateSearchFallbackAndResilience(t *testing.T) {
	ctx := context.Background()

	t.Run("falls back from title+author to title-only when PDF author is noisy", func(t *testing.T) {
		dir := t.TempDir()
		store, err := storage.NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
		if err != nil {
			t.Fatalf("NewLocalStore(): %v", err)
		}
		cat := newMemCatalog()
		_, _, err = cat.CreateBookFromIngest(ctx, catalog.IngestBookInput{
			Title:            "The Left Hand of Darkness",
			Authors:          []string{"Ursula K. Le Guin"},
			SHA256:           "2222222222222222222222222222222222222222222222222222222222222222",
			Format:           "epub",
			MimeType:         "application/epub+zip",
			SizeBytes:        100,
			OriginalFilename: "lhd.epub",
			StorageKey:       "22/2222222222222222222222222222222222222222222222222222222222222222.epub",
		})
		if err != nil {
			t.Fatalf("seed book: %v", err)
		}

		searcher := &stubMetadataSearcher{
			fn: func(_ context.Context, q metadata.Query) (metadata.SearchResult, error) {
				if q.Author != "" {
					// Simulate 0 hits when searching with noisy PDF author ("calibre").
					return metadata.SearchResult{Items: []metadata.Suggestion{}}, nil
				}
				return metadata.SearchResult{
					Items: []metadata.Suggestion{
						{
							Provider: "googlebooks",
							Title:    "Left Hand of Darkness",
							Authors:  []string{"Ursula Le Guin"},
						},
					},
				}, nil
			},
		}

		svc := NewService(store, cat).WithMetadataSearcher(searcher, slog.New(slog.NewTextHandler(io.Discard, nil)))
		pdfBytes := buildCustomTestPDF(t, "Left Hand of Darkness", "calibre", "0.2 0.2 0.2 rg")

		_, err = svc.Ingest(ctx, "lhd.pdf", bytes.NewReader(pdfBytes))
		var dupErr *PotentialDuplicateError
		if !errors.As(err, &dupErr) {
			t.Fatalf("expected *PotentialDuplicateError after title-only fallback, got %v", err)
		}
		if len(searcher.queries) != 2 {
			t.Errorf("searcher queries = %d, want 2 (title+author then title-only)", len(searcher.queries))
		}
		if dupErr.Matches[0].MatchReason != MatchReasonTitleAuthor {
			t.Errorf("MatchReason = %q, want %q", dupErr.Matches[0].MatchReason, MatchReasonTitleAuthor)
		}
	})

	t.Run("external metadata outage does not block non-duplicate upload", func(t *testing.T) {
		dir := t.TempDir()
		store, err := storage.NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
		if err != nil {
			t.Fatalf("NewLocalStore(): %v", err)
		}
		cat := newMemCatalog()
		searcher := &stubMetadataSearcher{
			fn: func(_ context.Context, _ metadata.Query) (metadata.SearchResult, error) {
				return metadata.SearchResult{}, errors.New("upstream unavailable")
			},
		}
		svc := NewService(store, cat).WithMetadataSearcher(searcher, slog.New(slog.NewTextHandler(io.Discard, nil)))
		pdfBytes := buildCustomTestPDF(t, "Unique Technical Notes", "Jane Author", "0.3 0.3 0.3 rg")

		res, err := svc.Ingest(ctx, "notes.pdf", bytes.NewReader(pdfBytes))
		if err != nil {
			t.Fatalf("Ingest() error = %v, want success despite external provider outage", err)
		}
		if res.Book.Title != "Unique Technical Notes" {
			t.Errorf("Title = %q, want %q", res.Book.Title, "Unique Technical Notes")
		}
	})

	t.Run("different authors with identical title do not trigger false duplicate", func(t *testing.T) {
		dir := t.TempDir()
		store, err := storage.NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
		if err != nil {
			t.Fatalf("NewLocalStore(): %v", err)
		}
		cat := newMemCatalog()
		_, _, err = cat.CreateBookFromIngest(ctx, catalog.IngestBookInput{
			Title:            "Home",
			Authors:          []string{"Toni Morrison"},
			SHA256:           "3333333333333333333333333333333333333333333333333333333333333333",
			Format:           "pdf",
			MimeType:         "application/pdf",
			SizeBytes:        100,
			OriginalFilename: "home-morrison.pdf",
			StorageKey:       "33/3333333333333333333333333333333333333333333333333333333333333333.pdf",
		})
		if err != nil {
			t.Fatalf("seed book: %v", err)
		}

		svc := NewService(store, cat)
		pdfBytes := buildCustomTestPDF(t, "Home", "Harlan Coben", "0.4 0.4 0.4 rg")
		res, err := svc.Ingest(ctx, "home-coben.pdf", bytes.NewReader(pdfBytes))
		if err != nil {
			t.Fatalf("Ingest() error = %v, want no duplicate for different author", err)
		}
		if res.Book.Title != "Home" {
			t.Errorf("Title = %q, want Home", res.Book.Title)
		}
	})

	t.Run("WarnOnlyDuplicates ingests while reporting potential duplicates", func(t *testing.T) {
		dir := t.TempDir()
		store, err := storage.NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
		if err != nil {
			t.Fatalf("NewLocalStore(): %v", err)
		}
		cat := newMemCatalog()
		existing, _, err := cat.CreateBookFromIngest(ctx, catalog.IngestBookInput{
			Title:            "The Dispossessed",
			Authors:          []string{"Ursula K. Le Guin"},
			SHA256:           "4444444444444444444444444444444444444444444444444444444444444444",
			Format:           "pdf",
			MimeType:         "application/pdf",
			SizeBytes:        100,
			OriginalFilename: "dispossessed.pdf",
			StorageKey:       "44/4444444444444444444444444444444444444444444444444444444444444444.pdf",
		})
		if err != nil {
			t.Fatalf("seed book: %v", err)
		}

		svc := NewService(store, cat)
		pdfBytes := buildCustomTestPDF(t, "Dispossessed", "Le Guin, Ursula", "0.5 0.5 0.5 rg")
		res, err := svc.IngestWithOptions(ctx, "dispossessed-v2.pdf", bytes.NewReader(pdfBytes), IngestOptions{
			WarnOnlyDuplicates: true,
		})
		if err != nil {
			t.Fatalf("IngestWithOptions(WarnOnlyDuplicates) error = %v", err)
		}
		if len(res.PotentialDuplicates) != 1 || res.PotentialDuplicates[0].Book.ID != existing.ID {
			t.Errorf("PotentialDuplicates = %+v, want match for %v", res.PotentialDuplicates, existing.ID)
		}
		if cat.created != 2 {
			t.Errorf("catalog created = %d, want 2", cat.created)
		}
	})
}

func TestAuthorNamesMatch(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"Ursula K. Le Guin", "Ursula Le Guin", true},
		{"Herbert, Frank", "Frank Herbert", true},
		{"F. Herbert", "Frank Herbert", true},
		{"Martin Kleppmann", "Martin Kleppmann", true},
		{"Brian Herbert", "Frank Herbert", false},
		{"Toni Morrison", "Harlan Coben", false},
		{"Plato", "Plato", true},
		{"Plato", "Aristotle", false},
	}

	for _, tc := range tests {
		if got := authorNamesMatch(tc.a, tc.b); got != tc.want {
			t.Errorf("authorNamesMatch(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
