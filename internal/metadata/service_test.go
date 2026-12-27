package metadata

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"bookkeeper-server/internal/catalog"
)

type stubBookLookup struct {
	book catalog.Book
}

func (s stubBookLookup) GetBook(_ context.Context, id uuid.UUID) (catalog.Book, error) {
	if id != s.book.ID {
		return catalog.Book{}, catalog.ErrNotFound
	}
	return s.book, nil
}

func TestProvidersAndAggregation(t *testing.T) {
	olSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search.json" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"docs": [{
				"key": "/works/OL123W",
				"title": "Designing Data-Intensive Applications",
				"author_name": ["Martin Kleppmann"],
				"publisher": ["O'Reilly Media"],
				"first_publish_year": 2017,
				"language": ["eng"],
				"isbn": ["1449373321", "9781449373320"],
				"subject": ["Databases", "Distributed Systems"],
				"number_of_pages_median": 616,
				"cover_i": 8231856
			}]
		}`))
	}))
	defer olSrv.Close()

	gbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/volumes" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"items": [{
				"id": "gb-vol-1",
				"volumeInfo": {
					"title": "Designing Data-Intensive Applications",
					"subtitle": "The Big Ideas Behind Reliable Systems",
					"authors": ["Martin Kleppmann"],
					"publisher": "O'Reilly Media",
					"publishedDate": "2017-03-16",
					"description": "Data is at the center of many challenges.",
					"language": "en",
					"pageCount": 611,
					"categories": ["Computers"],
					"industryIdentifiers": [{"type": "ISBN_13", "identifier": "9781449373320"}],
					"imageLinks": {"thumbnail": "http://books.google.com/cover.jpg"}
				}
			}]
		}`))
	}))
	defer gbSrv.Close()

	bookID := uuid.New()
	isbn13 := "9781449373320"
	svc := NewService(
		stubBookLookup{book: catalog.Book{
			ID:     bookID,
			Title:  "DDIA",
			ISBN13: &isbn13,
		}},
		NewOpenLibraryProvider(olSrv.Client(), olSrv.URL),
		NewGoogleBooksProvider(gbSrv.Client(), gbSrv.URL, ""),
	)

	res, err := svc.SuggestForBook(context.Background(), bookID)
	if err != nil {
		t.Fatalf("SuggestForBook() error = %v", err)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", res.Warnings)
	}
	if len(res.Items) != 2 {
		t.Fatalf("got %d suggestions, want 2", len(res.Items))
	}

	ol := res.Items[0]
	if ol.Provider != "openlibrary" || ol.ISBN13 == nil || *ol.ISBN13 != "9781449373320" || ol.CoverURL == nil {
		t.Errorf("unexpected OpenLibrary suggestion: %+v", ol)
	}

	gb := res.Items[1]
	if gb.Provider != "googlebooks" || gb.CoverURL == nil || *gb.CoverURL != "https://books.google.com/cover.jpg" {
		t.Errorf("unexpected GoogleBooks suggestion: %+v", gb)
	}
}

func TestPartialProviderFailureStillReturnsSuggestions(t *testing.T) {
	failingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream down", http.StatusBadGateway)
	}))
	defer failingSrv.Close()

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"docs":[{"key":"/works/OL1W","title":"Dune","author_name":["Frank Herbert"]}]}`))
	}))
	defer okSrv.Close()

	svc := NewService(
		nil,
		NewGoogleBooksProvider(failingSrv.Client(), failingSrv.URL, ""),
		NewOpenLibraryProvider(okSrv.Client(), okSrv.URL),
	)

	res, err := svc.Search(context.Background(), Query{Title: "Dune"})
	if err != nil {
		t.Fatalf("Search() unexpected error: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Title != "Dune" {
		t.Errorf("Items = %+v, want 1 item (Dune)", res.Items)
	}
	if len(res.Warnings) != 1 {
		t.Errorf("Warnings = %v, want 1 warning", res.Warnings)
	}
}

func TestSearchRejectsEmptyQuery(t *testing.T) {
	svc := NewService(nil)
	if _, err := svc.Search(context.Background(), Query{}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("Search(empty) error = %v, want ErrInvalidQuery", err)
	}
}

func TestFetchCover(t *testing.T) {
	// Minimal valid PNG header bytes recognized by http.DetectContentType
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/good.png" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
			return
		}
		_, _ = w.Write([]byte("not an image"))
	}))
	defer srv.Close()

	svc := NewService(nil)

	data, ext, err := svc.FetchCover(context.Background(), srv.URL+"/good.png")
	if err != nil {
		t.Fatalf("FetchCover(good) error = %v", err)
	}
	if ext != "png" || len(data) != len(pngBytes) {
		t.Errorf("FetchCover(good) = (%d bytes, %q), want (%d, png)", len(data), ext, len(pngBytes))
	}

	if _, _, err := svc.FetchCover(context.Background(), srv.URL+"/bad"); !errors.Is(err, ErrInvalidCoverImage) {
		t.Errorf("FetchCover(bad) error = %v, want ErrInvalidCoverImage", err)
	}
	if _, _, err := svc.FetchCover(context.Background(), "file:///etc/passwd"); !errors.Is(err, ErrInvalidCoverURL) {
		t.Errorf("FetchCover(file://) error = %v, want ErrInvalidCoverURL", err)
	}
}
