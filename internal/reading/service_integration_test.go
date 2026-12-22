//go:build integration

package reading_test

import (
	"context"
	"errors"
	"testing"

	"bookkeeper-server/internal/auth"
	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/reading"
	"bookkeeper-server/internal/testutil"
)

func TestReadingServiceAndUserIsolation(t *testing.T) {
	pool := testutil.NewTestDB(t)
	ctx := context.Background()

	authSvc := auth.NewService(pool)
	catSvc := catalog.NewService(pool)
	readSvc := reading.NewService(pool)

	adminSess, err := authSvc.SetupAdmin(ctx, "alice", "password123")
	if err != nil {
		t.Fatalf("SetupAdmin: %v", err)
	}
	alice := adminSess.User

	bob, err := authSvc.CreateUser(ctx, "bob", "password123", auth.RoleUser)
	if err != nil {
		t.Fatalf("CreateUser(bob): %v", err)
	}

	hash := testutil.FakeSHA256("reading-pdf")
	book, _, err := catSvc.CreateBookFromIngest(ctx, catalog.IngestBookInput{
		Title:            "Structure and Interpretation of Computer Programs",
		SHA256:           hash,
		Format:           "pdf",
		MimeType:         "application/pdf",
		SizeBytes:        4096,
		OriginalFilename: "sicp.pdf",
		StorageKey:       hash[:2] + "/" + hash + ".pdf",
	})
	if err != nil {
		t.Fatalf("CreateBookFromIngest: %v", err)
	}

	// Upsert reading progress using PDF page number (auto-derives location "page:15" and status "reading")
	page15 := int32(15)
	prog, err := readSvc.UpsertProgress(ctx, alice.ID, book.ID, reading.UpsertProgressInput{
		Page:     &page15,
		Progress: 0.25,
	})
	if err != nil {
		t.Fatalf("UpsertProgress(1): %v", err)
	}
	if prog.Location != "page:15" || prog.Status != reading.StatusReading || prog.StartedAt == nil || prog.FinishedAt != nil {
		t.Errorf("unexpected progress: %+v", prog)
	}

	// Update progress to finished (1.0)
	page60 := int32(60)
	progDone, err := readSvc.UpsertProgress(ctx, alice.ID, book.ID, reading.UpsertProgressInput{
		Page:     &page60,
		Progress: 1.0,
	})
	if err != nil {
		t.Fatalf("UpsertProgress(done): %v", err)
	}
	if progDone.Status != reading.StatusFinished || progDone.FinishedAt == nil {
		t.Errorf("expected finished progress with FinishedAt set, got %+v", progDone)
	}

	// ListProgress returns Alice's entry, and Bob has none
	aliceList, err := readSvc.ListProgress(ctx, alice.ID, 10, 0)
	if err != nil || len(aliceList) != 1 {
		t.Fatalf("ListProgress(alice) = (%d, %v), want 1", len(aliceList), err)
	}
	if _, err := readSvc.GetProgress(ctx, bob.ID, book.ID); !errors.Is(err, reading.ErrNotFound) {
		t.Errorf("GetProgress(bob) error = %v, want ErrNotFound", err)
	}

	// Bookmarks + user isolation
	bm, err := readSvc.CreateBookmark(ctx, alice.ID, book.ID, reading.CreateBookmarkInput{
		Page:  &page15,
		Label: testutil.StringPtr("Metacircular Evaluator"),
	})
	if err != nil {
		t.Fatalf("CreateBookmark: %v", err)
	}
	if err := readSvc.DeleteBookmark(ctx, bob.ID, book.ID, bm.ID); !errors.Is(err, reading.ErrNotFound) {
		t.Errorf("bob deleting alice's bookmark error = %v, want ErrNotFound", err)
	}
	if err := readSvc.DeleteBookmark(ctx, alice.ID, book.ID, bm.ID); err != nil {
		t.Fatalf("alice DeleteBookmark: %v", err)
	}

	// Annotations CRUD + user isolation
	ann, err := readSvc.CreateAnnotation(ctx, alice.ID, book.ID, reading.CreateAnnotationInput{
		Page:  &page15,
		Quote: testutil.StringPtr("Programs must be written for people to read"),
		Note:  testutil.StringPtr("Great quote"),
	})
	if err != nil {
		t.Fatalf("CreateAnnotation: %v", err)
	}
	if ann.Color != "yellow" {
		t.Errorf("default color = %q, want yellow", ann.Color)
	}

	updatedAnn, err := readSvc.UpdateAnnotation(ctx, alice.ID, book.ID, ann.ID, reading.UpdateAnnotationInput{
		Note:  testutil.StringPtr("Updated note"),
		Color: testutil.StringPtr("blue"),
	})
	if err != nil {
		t.Fatalf("UpdateAnnotation: %v", err)
	}
	if updatedAnn.Color != "blue" || updatedAnn.Note == nil || *updatedAnn.Note != "Updated note" {
		t.Errorf("unexpected updated annotation: %+v", updatedAnn)
	}

	if err := readSvc.DeleteAnnotation(ctx, bob.ID, book.ID, ann.ID); !errors.Is(err, reading.ErrNotFound) {
		t.Errorf("bob deleting alice's annotation error = %v, want ErrNotFound", err)
	}
	if err := readSvc.DeleteAnnotation(ctx, alice.ID, book.ID, ann.ID); err != nil {
		t.Fatalf("alice DeleteAnnotation: %v", err)
	}
}
