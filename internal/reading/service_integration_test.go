//go:build integration

package reading_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"bookkeeper-server/internal/auth"
	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/ingest"
	"bookkeeper-server/internal/reading"
	"bookkeeper-server/internal/storage"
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

	// Update progress to finished (1.0) without location or page
	progDone, err := readSvc.UpsertProgress(ctx, alice.ID, book.ID, reading.UpsertProgressInput{
		Status:   reading.StatusFinished,
		Progress: 1.0,
	})
	if err != nil {
		t.Fatalf("UpsertProgress(done): %v", err)
	}
	if progDone.Status != reading.StatusFinished || progDone.FinishedAt == nil {
		t.Errorf("expected finished progress with FinishedAt set, got %+v", progDone)
	}

	// Reset to unread without location or page
	progUnread, err := readSvc.UpsertProgress(ctx, alice.ID, book.ID, reading.UpsertProgressInput{
		Status:   reading.StatusUnread,
		Progress: 0,
	})
	if err != nil {
		t.Fatalf("UpsertProgress(unread): %v", err)
	}
	if progUnread.Status != reading.StatusUnread || progUnread.Progress != 0 || progUnread.Location != "" || progUnread.Page != nil || progUnread.FinishedAt != nil {
		t.Errorf("expected clean unread reset, got %+v", progUnread)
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

	// DeleteAllAnnotations removes all of Alice's annotations while preserving Bob's
	if _, err := readSvc.CreateAnnotation(ctx, alice.ID, book.ID, reading.CreateAnnotationInput{
		Page: &page15,
		Note: testutil.StringPtr("Alice note 1"),
	}); err != nil {
		t.Fatalf("CreateAnnotation(alice 1): %v", err)
	}
	if _, err := readSvc.CreateAnnotation(ctx, alice.ID, book.ID, reading.CreateAnnotationInput{
		Page: &page15,
		Note: testutil.StringPtr("Alice note 2"),
	}); err != nil {
		t.Fatalf("CreateAnnotation(alice 2): %v", err)
	}
	if _, err := readSvc.CreateAnnotation(ctx, bob.ID, book.ID, reading.CreateAnnotationInput{
		Page: &page15,
		Note: testutil.StringPtr("Bob note"),
	}); err != nil {
		t.Fatalf("CreateAnnotation(bob): %v", err)
	}

	deleted, err := readSvc.DeleteAllAnnotations(ctx, alice.ID, book.ID)
	if err != nil || deleted != 2 {
		t.Fatalf("DeleteAllAnnotations(alice) = (%d, %v), want (2, nil)", deleted, err)
	}
	aliceLeft, err := readSvc.ListAnnotations(ctx, alice.ID, book.ID)
	if err != nil || len(aliceLeft) != 0 {
		t.Errorf("alice remaining annotations = (%d, %v), want 0", len(aliceLeft), err)
	}
	bobLeft, err := readSvc.ListAnnotations(ctx, bob.ID, book.ID)
	if err != nil || len(bobLeft) != 1 {
		t.Errorf("bob remaining annotations = (%d, %v), want 1", len(bobLeft), err)
	}
}

func buildPDFWithHighlight(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, 4)
	writeObj := func(num int, body string) {
		offsets = append(offsets, buf.Len())
		_, _ = fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 400] /Annots [4 0 R] >>`)
	writeObj(4, `<< /Type /Annot /Subtype /Highlight /Rect [20 300 120 340] /C [1 1 0] /Contents (Pre-existing highlight) >>`)

	xrefOffset := buf.Len()
	_, _ = fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		_, _ = fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	_, _ = fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefOffset)
	return buf.Bytes()
}

func TestOptInPDFHighlightImportAndCleanNewUsers(t *testing.T) {
	pool := testutil.NewTestDB(t)
	ctx := context.Background()

	dir := t.TempDir()
	store, err := storage.NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	authSvc := auth.NewService(pool)
	catSvc := catalog.NewService(pool)
	ingSvc := ingest.NewService(store, catSvc)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	readSvc := reading.NewService(pool).WithPDFImporter(catSvc, store, logger)

	aliceSess, err := authSvc.SetupAdmin(ctx, "alice", "password123")
	if err != nil {
		t.Fatalf("SetupAdmin: %v", err)
	}
	bob, err := authSvc.CreateUser(ctx, "bob", "password123", auth.RoleUser)
	if err != nil {
		t.Fatalf("CreateUser(bob): %v", err)
	}

	res, err := ingSvc.Ingest(ctx, "highlighted.pdf", bytes.NewReader(buildPDFWithHighlight(t)))
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if res.EmbeddedHighlightCount != 1 {
		t.Fatalf("EmbeddedHighlightCount = %d, want 1", res.EmbeddedHighlightCount)
	}

	// Both users start clean by default before opting in
	aliceInitial, err := readSvc.ListAnnotations(ctx, aliceSess.User.ID, res.Book.ID)
	if err != nil || len(aliceInitial) != 0 {
		t.Fatalf("alice initial ListAnnotations = (%d, %v), want 0", len(aliceInitial), err)
	}

	// Uploader (Alice) opts to preserve/import existing highlights
	imported, err := readSvc.ImportPDFHighlights(ctx, aliceSess.User.ID, res.Book.ID)
	if err != nil {
		t.Fatalf("ImportPDFHighlights(alice): %v", err)
	}
	if imported.Imported != 1 || len(imported.Items) != 1 {
		t.Fatalf("ImportPDFHighlights(alice) = (%d, %d), want (1, 1)", imported.Imported, len(imported.Items))
	}
	h := imported.Items[0]
	if h.Source != reading.SourcePDFImport || h.Position == nil || len(h.Position.Rects) != 1 {
		t.Errorf("unexpected imported highlight: %+v", h)
	}

	// New user (Bob) still starts completely clean
	bobList, err := readSvc.ListAnnotations(ctx, bob.ID, res.Book.ID)
	if err != nil || len(bobList) != 0 {
		t.Fatalf("bob ListAnnotations = (%d, %v), want 0", len(bobList), err)
	}

	// Alice can edit and delete her imported highlight
	edited, err := readSvc.UpdateAnnotation(ctx, aliceSess.User.ID, res.Book.ID, h.ID, reading.UpdateAnnotationInput{
		Note:  testutil.StringPtr("Edited note"),
		Color: testutil.StringPtr("green"),
	})
	if err != nil {
		t.Fatalf("UpdateAnnotation: %v", err)
	}
	if edited.Color != "green" || edited.Note == nil || *edited.Note != "Edited note" {
		t.Errorf("unexpected edited highlight: %+v", edited)
	}

	if err := readSvc.DeleteAnnotation(ctx, aliceSess.User.ID, res.Book.ID, h.ID); err != nil {
		t.Fatalf("DeleteAnnotation: %v", err)
	}
	afterDelete, err := readSvc.ListAnnotations(ctx, aliceSess.User.ID, res.Book.ID)
	if err != nil || len(afterDelete) != 0 {
		t.Errorf("expected 0 annotations after delete, got (%d, %v)", len(afterDelete), err)
	}
}

func TestDeleteAllAnnotationsStripsStoredPDF(t *testing.T) {
	pool := testutil.NewTestDB(t)
	ctx := context.Background()

	dir := t.TempDir()
	store, err := storage.NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	authSvc := auth.NewService(pool)
	catSvc := catalog.NewService(pool)
	ingSvc := ingest.NewService(store, catSvc)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	readSvc := reading.NewService(pool).WithPDFImporter(catSvc, store, logger)

	aliceSess, err := authSvc.SetupAdmin(ctx, "alice", "password123")
	if err != nil {
		t.Fatalf("SetupAdmin: %v", err)
	}

	res, err := ingSvc.Ingest(ctx, "highlighted.pdf", bytes.NewReader(buildPDFWithHighlight(t)))
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if res.EmbeddedHighlightCount != 1 {
		t.Fatalf("EmbeddedHighlightCount = %d, want 1", res.EmbeddedHighlightCount)
	}
	origSHA := res.File.SHA256
	origKey := res.File.StorageKey

	// Import highlight first so Alice has a DB annotation as well.
	imported, err := readSvc.ImportPDFHighlights(ctx, aliceSess.User.ID, res.Book.ID)
	if err != nil || imported.Imported != 1 {
		t.Fatalf("ImportPDFHighlights = (%d, %v), want (1, nil)", imported.Imported, err)
	}

	// DeleteAllAnnotations deletes Alice's annotations AND strips embedded highlights from the PDF.
	deleted, err := readSvc.DeleteAllAnnotations(ctx, aliceSess.User.ID, res.Book.ID)
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteAllAnnotations = (%d, %v), want (1, nil)", deleted, err)
	}

	updatedBook, err := catSvc.GetBook(ctx, res.Book.ID)
	if err != nil {
		t.Fatalf("GetBook: %v", err)
	}
	if len(updatedBook.Files) != 1 {
		t.Fatalf("got %d files, want 1", len(updatedBook.Files))
	}
	updatedFile := updatedBook.Files[0]
	if updatedFile.SHA256 == origSHA || updatedFile.StorageKey == origKey {
		t.Fatalf("expected file SHA256/StorageKey to change after stripping; still (%s, %s)", updatedFile.SHA256, updatedFile.StorageKey)
	}

	// Old highlighted PDF should be removed from storage.
	if _, err := store.OpenOriginal(ctx, origKey); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("OpenOriginal(oldKey) error = %v, want ErrNotFound", err)
	}

	// New stored PDF should have 0 embedded highlights.
	cleanFile, err := store.OpenOriginal(ctx, updatedFile.StorageKey)
	if err != nil {
		t.Fatalf("OpenOriginal(newKey): %v", err)
	}
	defer func() { _ = cleanFile.Close() }()
	if count := ingest.CountPDFHighlights(ctx, cleanFile); count != 0 {
		t.Errorf("CountPDFHighlights(stripped) = %d, want 0", count)
	}

	// Subsequent ImportPDFHighlights should find nothing to import.
	reimport, err := readSvc.ImportPDFHighlights(ctx, aliceSess.User.ID, res.Book.ID)
	if err != nil || reimport.Imported != 0 || len(reimport.Items) != 0 {
		t.Errorf("ImportPDFHighlights after strip = (%d, %d, %v), want (0, 0, nil)", reimport.Imported, len(reimport.Items), err)
	}
}

func TestReadingListOrderingAndUserIsolation(t *testing.T) {
	pool := testutil.NewTestDB(t)
	ctx := context.Background()

	authSvc := auth.NewService(pool)
	catSvc := catalog.NewService(pool)
	readSvc := reading.NewService(pool).WithPDFImporter(catSvc, nil, nil)

	aliceSess, err := authSvc.SetupAdmin(ctx, "alice", "password123")
	if err != nil {
		t.Fatalf("SetupAdmin: %v", err)
	}
	bob, err := authSvc.CreateUser(ctx, "bob", "password123", auth.RoleUser)
	if err != nil {
		t.Fatalf("CreateUser(bob): %v", err)
	}

	h1 := testutil.FakeSHA256("rl-book-1")
	b1, _, err := catSvc.CreateBookFromIngest(ctx, catalog.IngestBookInput{
		Title: "Book One", SHA256: h1, Format: "pdf", MimeType: "application/pdf",
		SizeBytes: 100, OriginalFilename: "one.pdf", StorageKey: h1[:2] + "/" + h1 + ".pdf",
	})
	if err != nil {
		t.Fatalf("CreateBookFromIngest(1): %v", err)
	}
	h2 := testutil.FakeSHA256("rl-book-2")
	b2, _, err := catSvc.CreateBookFromIngest(ctx, catalog.IngestBookInput{
		Title: "Book Two", SHA256: h2, Format: "pdf", MimeType: "application/pdf",
		SizeBytes: 100, OriginalFilename: "two.pdf", StorageKey: h2[:2] + "/" + h2 + ".pdf",
	})
	if err != nil {
		t.Fatalf("CreateBookFromIngest(2): %v", err)
	}

	// Append b1 then b2 to Alice's queue
	if _, err := readSvc.AddToReadingList(ctx, aliceSess.User.ID, b1.ID); err != nil {
		t.Fatalf("AddToReadingList(b1): %v", err)
	}
	if _, err := readSvc.AddToReadingList(ctx, aliceSess.User.ID, b2.ID); err != nil {
		t.Fatalf("AddToReadingList(b2): %v", err)
	}

	list, err := readSvc.ListReadingList(ctx, aliceSess.User.ID)
	if err != nil || len(list) != 2 || list[0].BookID != b1.ID || list[1].BookID != b2.ID {
		t.Fatalf("ListReadingList(alice) = (%+v, %v), want [b1, b2]", list, err)
	}
	if list[0].Book == nil || list[0].Book.Title != "Book One" {
		t.Errorf("expected hydrated book on ReadingListItem, got %+v", list[0])
	}

	// Bob's queue is independent
	bobList, err := readSvc.ListReadingList(ctx, bob.ID)
	if err != nil || len(bobList) != 0 {
		t.Fatalf("ListReadingList(bob) = (%d, %v), want 0", len(bobList), err)
	}

	// Reorder Alice's queue to [b2, b1]
	reordered, err := readSvc.ReorderReadingList(ctx, aliceSess.User.ID, []uuid.UUID{b2.ID, b1.ID})
	if err != nil || len(reordered) != 2 || reordered[0].BookID != b2.ID || reordered[1].BookID != b1.ID {
		t.Fatalf("ReorderReadingList = (%+v, %v), want [b2, b1]", reordered, err)
	}

	// Remove b2
	if err := readSvc.RemoveFromReadingList(ctx, aliceSess.User.ID, b2.ID); err != nil {
		t.Fatalf("RemoveFromReadingList(b2): %v", err)
	}
	remaining, err := readSvc.ListReadingList(ctx, aliceSess.User.ID)
	if err != nil || len(remaining) != 1 || remaining[0].BookID != b1.ID {
		t.Fatalf("remaining reading list = (%+v, %v), want [b1]", remaining, err)
	}
}
