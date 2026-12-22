//go:build integration

package catalog_test

import (
	"context"
	"errors"
	"testing"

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
