//go:build integration

package catalog_test

import (
	"context"
	"errors"
	"testing"

	"bookkeeper-server/internal/auth"
	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/testutil"
)

func TestCatalogServiceCRUD(t *testing.T) {
	pool := testutil.NewTestDB(t)
	svc := catalog.NewService(pool)
	ctx := context.Background()

	hash1 := testutil.FakeSHA256("dune-pdf")
	coverPath := "covers/" + hash1 + ".jpg"

	created, file, err := svc.CreateBookFromIngest(ctx, catalog.IngestBookInput{
		Title:            "The Dune Chronicles",
		Subtitle:         testutil.StringPtr("Book One"),
		Description:      testutil.StringPtr("Desert planet politics."),
		Publisher:        testutil.StringPtr("Chilton"),
		PublishedDate:    testutil.StringPtr("1965"),
		Language:         testutil.StringPtr("en"),
		ISBN13:           testutil.StringPtr("9780441172719"),
		CoverPath:        &coverPath,
		Authors:          []string{"Frank Herbert"},
		Tags:             []string{"Sci-Fi", "Classic"},
		SHA256:           hash1,
		Format:           "pdf",
		MimeType:         "application/pdf",
		SizeBytes:        1024,
		OriginalFilename: "dune.pdf",
		StorageKey:       hash1[:2] + "/" + hash1 + ".pdf",
	})
	if err != nil {
		t.Fatalf("CreateBookFromIngest() error = %v", err)
	}

	if created.SortTitle != "Dune Chronicles" {
		t.Errorf("SortTitle = %q, want %q", created.SortTitle, "Dune Chronicles")
	}
	if !created.HasCover {
		t.Errorf("HasCover = false, want true")
	}
	if len(created.Authors) != 1 || created.Authors[0].SortName != "Herbert, Frank" {
		t.Errorf("Authors = %+v, want Herbert, Frank", created.Authors)
	}
	if len(created.Tags) != 2 || created.Tags[0] != "classic" || created.Tags[1] != "sci-fi" {
		t.Errorf("Tags = %+v, want [classic sci-fi]", created.Tags)
	}
	if file.SHA256 != hash1 {
		t.Errorf("file.SHA256 = %q, want %q", file.SHA256, hash1)
	}

	// FindFileBySHA256
	foundBook, foundFile, err := svc.FindFileBySHA256(ctx, hash1)
	if err != nil {
		t.Fatalf("FindFileBySHA256() error = %v", err)
	}
	if foundBook.ID != created.ID || foundFile.ID != file.ID {
		t.Errorf("FindFileBySHA256() returned (%v, %v), want (%v, %v)", foundBook.ID, foundFile.ID, created.ID, file.ID)
	}

	if _, _, err := svc.FindFileBySHA256(ctx, testutil.FakeSHA256("missing")); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("FindFileBySHA256(missing) error = %v, want ErrNotFound", err)
	}

	// Create a second book to verify ListBooks ordering & pagination
	hash2 := testutil.FakeSHA256("alpha-pdf")
	_, _, err = svc.CreateBookFromIngest(ctx, catalog.IngestBookInput{
		Title:            "A Canticle for Leibowitz",
		Authors:          []string{"Walter M. Miller Jr."},
		SHA256:           hash2,
		Format:           "pdf",
		MimeType:         "application/pdf",
		SizeBytes:        2048,
		OriginalFilename: "canticle.pdf",
		StorageKey:       hash2[:2] + "/" + hash2 + ".pdf",
	})
	if err != nil {
		t.Fatalf("CreateBookFromIngest(2) error = %v", err)
	}

	page, err := svc.ListBooks(ctx, catalog.ListBooksParams{Limit: 1, Offset: 0})
	if err != nil {
		t.Fatalf("ListBooks() error = %v", err)
	}
	if page.Total != 2 || len(page.Items) != 1 {
		t.Fatalf("ListBooks() total=%d len=%d, want 2/1", page.Total, len(page.Items))
	}
	// "Canticle for Leibowitz" sorts before "Dune Chronicles"
	if page.Items[0].Title != "A Canticle for Leibowitz" {
		t.Errorf("first sorted book = %q, want %q", page.Items[0].Title, "A Canticle for Leibowitz")
	}

	// UpdateBook: partial update + replace authors and tags while keeping cover intact
	newAuthors := []string{"Frank Herbert", "Brian Herbert"}
	newTags := []string{"Space Opera"}
	updated, err := svc.UpdateBook(ctx, created.ID, catalog.UpdateBookInput{
		Title:   testutil.StringPtr("Dune"),
		Authors: &newAuthors,
		Tags:    &newTags,
	})
	if err != nil {
		t.Fatalf("UpdateBook() error = %v", err)
	}
	if updated.Title != "Dune" || updated.SortTitle != "Dune" {
		t.Errorf("updated title/sort = %q/%q, want Dune/Dune", updated.Title, updated.SortTitle)
	}
	if !updated.HasCover || updated.CoverPath == nil || *updated.CoverPath != coverPath {
		t.Errorf("UpdateBook cleared CoverPath: got %v, want %q", updated.CoverPath, coverPath)
	}
	if len(updated.Authors) != 2 {
		t.Errorf("updated authors count = %d, want 2", len(updated.Authors))
	}
	if len(updated.Tags) != 1 || updated.Tags[0] != "space opera" {
		t.Errorf("updated tags = %+v, want [space opera]", updated.Tags)
	}

	// DeleteBook
	if err := svc.DeleteBook(ctx, created.ID); err != nil {
		t.Fatalf("DeleteBook() error = %v", err)
	}
	if _, err := svc.GetBook(ctx, created.ID); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("GetBook after delete error = %v, want ErrNotFound", err)
	}
	if err := svc.DeleteBook(ctx, created.ID); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("second DeleteBook error = %v, want ErrNotFound", err)
	}
}

func TestCatalogAuthorsTagsSeriesAndShelves(t *testing.T) {
	pool := testutil.NewTestDB(t)
	ctx := context.Background()

	authSvc := auth.NewService(pool)
	svc := catalog.NewService(pool)

	aliceSess, err := authSvc.SetupAdmin(ctx, "alice", "password123")
	if err != nil {
		t.Fatalf("SetupAdmin: %v", err)
	}
	bob, err := authSvc.CreateUser(ctx, "bob", "password123", auth.RoleUser)
	if err != nil {
		t.Fatalf("CreateUser(bob): %v", err)
	}

	h1 := testutil.FakeSHA256("earthsea-1")
	b1, _, err := svc.CreateBookFromIngest(ctx, catalog.IngestBookInput{
		Title:            "A Wizard of Earthsea",
		Authors:          []string{"Ursula K. Le Guin"},
		Tags:             []string{"Fantasy", "Classic"},
		SHA256:           h1,
		Format:           "pdf",
		MimeType:         "application/pdf",
		SizeBytes:        1000,
		OriginalFilename: "earthsea1.pdf",
		StorageKey:       h1[:2] + "/" + h1 + ".pdf",
	})
	if err != nil {
		t.Fatalf("CreateBookFromIngest(1): %v", err)
	}

	h2 := testutil.FakeSHA256("earthsea-2")
	b2, _, err := svc.CreateBookFromIngest(ctx, catalog.IngestBookInput{
		Title:            "The Tombs of Atuan",
		Authors:          []string{"Ursula K. Le Guin"},
		Tags:             []string{"Fantasy"},
		SHA256:           h2,
		Format:           "pdf",
		MimeType:         "application/pdf",
		SizeBytes:        1200,
		OriginalFilename: "earthsea2.pdf",
		StorageKey:       h2[:2] + "/" + h2 + ".pdf",
	})
	if err != nil {
		t.Fatalf("CreateBookFromIngest(2): %v", err)
	}

	// Authors & Tags browsing
	authors, err := svc.ListAuthors(ctx)
	if err != nil || len(authors) != 1 || authors[0].BookCount != 2 {
		t.Fatalf("ListAuthors() = (%+v, %v), want 1 author with book_count=2", authors, err)
	}
	authorBooks, err := svc.ListAuthorBooks(ctx, authors[0].ID)
	if err != nil || len(authorBooks) != 2 {
		t.Fatalf("ListAuthorBooks() = (%d, %v), want 2", len(authorBooks), err)
	}

	tags, err := svc.ListTags(ctx)
	if err != nil || len(tags) != 2 {
		t.Fatalf("ListTags() = (%+v, %v), want 2 tags", tags, err)
	}
	tagBooks, err := svc.ListTagBooks(ctx, tags[1].ID) // "fantasy"
	if err != nil || len(tagBooks) != 2 {
		t.Fatalf("ListTagBooks(fantasy) = (%d, %v), want 2", len(tagBooks), err)
	}

	// Series CRUD + ordering by series_index
	ser, err := svc.CreateSeries(ctx, catalog.CreateSeriesInput{Name: "The Earthsea Cycle"})
	if err != nil {
		t.Fatalf("CreateSeries(): %v", err)
	}
	if _, err := svc.CreateSeries(ctx, catalog.CreateSeriesInput{Name: "The Earthsea Cycle"}); !errors.Is(err, catalog.ErrConflict) {
		t.Errorf("duplicate CreateSeries() error = %v, want ErrConflict", err)
	}

	idx1 := 1.0
	idx2 := 2.0
	if _, err := svc.UpdateBook(ctx, b2.ID, catalog.UpdateBookInput{SeriesID: &ser.ID, SeriesIndex: &idx2}); err != nil {
		t.Fatalf("UpdateBook(b2 series): %v", err)
	}
	updatedB1, err := svc.UpdateBook(ctx, b1.ID, catalog.UpdateBookInput{SeriesID: &ser.ID, SeriesIndex: &idx1})
	if err != nil {
		t.Fatalf("UpdateBook(b1 series): %v", err)
	}
	if updatedB1.Series == nil || updatedB1.Series.ID != ser.ID || updatedB1.SeriesIndex == nil || *updatedB1.SeriesIndex != 1.0 {
		t.Errorf("unexpected series on book: %+v", updatedB1)
	}

	detail, err := svc.GetSeries(ctx, ser.ID)
	if err != nil || len(detail.Books) != 2 || detail.Books[0].ID != b1.ID || detail.Books[1].ID != b2.ID {
		t.Fatalf("GetSeries() order = %+v, err=%v, want [b1, b2]", detail.Books, err)
	}

	// Per-user shelves + cross-user isolation
	shelf, err := svc.CreateShelf(ctx, aliceSess.User.ID, catalog.CreateShelfInput{
		Name:        "Favorites",
		Description: testutil.StringPtr("All-time greats"),
	})
	if err != nil {
		t.Fatalf("CreateShelf(): %v", err)
	}
	if err := svc.AddBookToShelf(ctx, aliceSess.User.ID, shelf.ID, b1.ID); err != nil {
		t.Fatalf("AddBookToShelf(): %v", err)
	}
	// Bob cannot view or modify Alice's shelf
	if _, err := svc.GetShelf(ctx, bob.ID, shelf.ID); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("bob GetShelf(alice) error = %v, want ErrNotFound", err)
	}
	if err := svc.AddBookToShelf(ctx, bob.ID, shelf.ID, b2.ID); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("bob AddBookToShelf(alice) error = %v, want ErrNotFound", err)
	}

	shelfDetail, err := svc.GetShelf(ctx, aliceSess.User.ID, shelf.ID)
	if err != nil || len(shelfDetail.Books) != 1 || shelfDetail.Books[0].ID != b1.ID {
		t.Fatalf("GetShelf(alice) = (%+v, %v), want 1 book (b1)", shelfDetail, err)
	}
	bookShelves, err := svc.ListBookShelves(ctx, aliceSess.User.ID, b1.ID)
	if err != nil || len(bookShelves) != 1 || bookShelves[0].ID != shelf.ID {
		t.Fatalf("ListBookShelves(alice, b1) = (%+v, %v), want [shelf]", bookShelves, err)
	}

	if err := svc.RemoveBookFromShelf(ctx, aliceSess.User.ID, shelf.ID, b1.ID); err != nil {
		t.Fatalf("RemoveBookFromShelf(): %v", err)
	}
	if err := svc.DeleteShelf(ctx, aliceSess.User.ID, shelf.ID); err != nil {
		t.Fatalf("DeleteShelf(): %v", err)
	}
	if err := svc.DeleteSeries(ctx, ser.ID); err != nil {
		t.Fatalf("DeleteSeries(): %v", err)
	}
}

func TestCatalogFindCandidateBooks(t *testing.T) {
	pool := testutil.NewTestDB(t)
	ctx := context.Background()
	svc := catalog.NewService(pool)

	h1 := testutil.FakeSHA256("cand-1")
	b1, _, err := svc.CreateBookFromIngest(ctx, catalog.IngestBookInput{
		Title:            "The Dune Chronicles: Deluxe Edition",
		Authors:          []string{"Frank Herbert"},
		ISBN10:           testutil.StringPtr("0-441-17271-7"),
		ISBN13:           testutil.StringPtr("978-0-441-17271-9"),
		SHA256:           h1,
		Format:           "pdf",
		MimeType:         "application/pdf",
		SizeBytes:        1000,
		OriginalFilename: "dune.pdf",
		StorageKey:       h1[:2] + "/" + h1 + ".pdf",
	})
	if err != nil {
		t.Fatalf("CreateBookFromIngest(1): %v", err)
	}

	h2 := testutil.FakeSHA256("cand-2")
	b2, _, err := svc.CreateBookFromIngest(ctx, catalog.IngestBookInput{
		Title:            "A Wizard of Earthsea",
		Authors:          []string{"Ursula K. Le Guin"},
		SHA256:           h2,
		Format:           "pdf",
		MimeType:         "application/pdf",
		SizeBytes:        1000,
		OriginalFilename: "earthsea.pdf",
		StorageKey:       h2[:2] + "/" + h2 + ".pdf",
	})
	if err != nil {
		t.Fatalf("CreateBookFromIngest(2): %v", err)
	}

	// Match hyphenated ISBN-13 in DB with normalized digits.
	byISBN13, err := svc.FindCandidateBooks(ctx, catalog.CandidateBookQuery{
		ISBN13s: []string{"9780441172719"},
	})
	if err != nil || len(byISBN13) != 1 || byISBN13[0].ID != b1.ID {
		t.Fatalf("FindCandidateBooks(isbn13) = (%+v, %v), want [%v]", byISBN13, err, b1.ID)
	}

	// Match hyphenated ISBN-10 in DB with normalized digits.
	byISBN10, err := svc.FindCandidateBooks(ctx, catalog.CandidateBookQuery{
		ISBN10s: []string{"0441172717"},
	})
	if err != nil || len(byISBN10) != 1 || byISBN10[0].ID != b1.ID {
		t.Fatalf("FindCandidateBooks(isbn10) = (%+v, %v), want [%v]", byISBN10, err, b1.ID)
	}

	// Match colon-prefix sort_title ("dune chronicles") and leading-article sort_title ("wizard of earthsea").
	byTitles, err := svc.FindCandidateBooks(ctx, catalog.CandidateBookQuery{
		NormalizedTitles: []string{"dune chronicles", "wizard of earthsea"},
	})
	if err != nil || len(byTitles) != 2 {
		t.Fatalf("FindCandidateBooks(titles) = (%d books, %v), want 2", len(byTitles), err)
	}

	// Matching both ISBN and title deduplicates to a single book row.
	deduped, err := svc.FindCandidateBooks(ctx, catalog.CandidateBookQuery{
		ISBN13s:          []string{"9780441172719"},
		NormalizedTitles: []string{"dune chronicles"},
	})
	if err != nil || len(deduped) != 1 || deduped[0].ID != b1.ID {
		t.Fatalf("FindCandidateBooks(deduped) = (%d books, %v), want 1 (%v)", len(deduped), err, b1.ID)
	}
	_ = b2
}
