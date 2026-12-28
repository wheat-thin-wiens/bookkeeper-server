package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"testing"

	"bookkeeper-server/internal/storage"
)

// buildValidTestPDF generates a minimal, spec-compliant 2-page PDF with an Info dictionary
// so both pdfcpu and pdftoppm can parse and render it without checking binary blobs into git.
func buildValidTestPDF(t *testing.T) []byte {
	t.Helper()

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")

	offsets := make([]int, 0, 6)
	writeObj := func(num int, body string) {
		offsets = append(offsets, buf.Len())
		_, _ = fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 400] /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 400] /Contents 5 0 R >>`)
	writeObj(5, "<< /Length 28 >>\nstream\n0.2 0.4 0.8 rg 20 20 260 360 re f\nendstream")
	writeObj(6, `<< /Title (Designing Data-Intensive Applications) /Author (Martin Kleppmann; Co Author) /Subject (Distributed systems guide) /Keywords (databases, distributed systems; databases) /CreationDate (D:20170316120000Z) >>`)

	xrefOffset := buf.Len()
	_, _ = fmt.Fprintf(&buf, "xref\n0 %d\n", len(offsets)+1)
	buf.WriteString("0000000000 65535 f \n")
	for _, off := range offsets {
		_, _ = fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	_, _ = fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R /Info 6 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefOffset)

	return buf.Bytes()
}

func TestIngestPDFMetadataPageCountAndCover(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore() error = %v", err)
	}

	cat := newMemCatalog()
	svc := NewService(store, cat)
	pdfBytes := buildValidTestPDF(t)

	res, err := svc.Ingest(context.Background(), "ddia.pdf", bytes.NewReader(pdfBytes))
	if err != nil {
		t.Fatalf("Ingest(pdf) error = %v", err)
	}

	if res.Book.Title != "Designing Data-Intensive Applications" {
		t.Errorf("Title = %q, want %q", res.Book.Title, "Designing Data-Intensive Applications")
	}
	if len(res.Book.Authors) != 2 || res.Book.Authors[0].Name != "Martin Kleppmann" || res.Book.Authors[1].Name != "Co Author" {
		t.Errorf("Authors = %+v, want [Martin Kleppmann, Co Author]", res.Book.Authors)
	}
	if len(res.Book.Tags) != 2 {
		t.Errorf("Tags = %+v, want 2 deduplicated tags", res.Book.Tags)
	}
	if res.File.PageCount == nil || *res.File.PageCount != 2 {
		t.Errorf("PageCount = %v, want 2", res.File.PageCount)
	}

	if _, err := exec.LookPath("pdftoppm"); err == nil {
		if !res.Book.HasCover || res.Book.CoverPath == nil {
			t.Fatalf("expected pdftoppm to render page-1 cover")
		}
		cf, err := store.OpenDerived(context.Background(), *res.Book.CoverPath)
		if err != nil {
			t.Fatalf("OpenDerived(cover) error = %v", err)
		}
		defer func() { _ = cf.Close() }()

		magic := make([]byte, 2)
		if _, err := cf.Read(magic); err != nil {
			t.Fatalf("read cover magic: %v", err)
		}
		if magic[0] != 0xff || magic[1] != 0xd8 {
			t.Errorf("cover magic = %x, want JPEG (ffd8)", magic)
		}
	}
}

func TestParsePDFDate(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"D:20240512153000Z", "2024-05-12"},
		{"D:202109", "2021-09"},
		{"D:1999", "1999"},
		{"2020-01-15", "2020-01-15"},
	}

	for _, tc := range tests {
		got := parsePDFDate(tc.in)
		if got == nil || *got != tc.want {
			t.Errorf("parsePDFDate(%q) = %v, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIngestWithOptionsStripPDFHighlights(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore() error = %v", err)
	}

	cat := newMemCatalog()
	svc := NewService(store, cat)
	pdfBytes := buildHighlightedTestPDF(t)
	origSum := sha256.Sum256(pdfBytes)
	origHash := hex.EncodeToString(origSum[:])

	ctx := context.Background()
	res, err := svc.IngestWithOptions(ctx, "highlighted.pdf", bytes.NewReader(pdfBytes), IngestOptions{
		StripPDFHighlights: true,
	})
	if err != nil {
		t.Fatalf("IngestWithOptions() error = %v", err)
	}
	if res.EmbeddedHighlightCount != 0 {
		t.Errorf("EmbeddedHighlightCount = %d, want 0", res.EmbeddedHighlightCount)
	}
	if res.File.SHA256 == origHash {
		t.Errorf("expected stripped PDF to have a different SHA-256 than the highlighted input")
	}

	stored, err := store.OpenOriginal(ctx, res.File.StorageKey)
	if err != nil {
		t.Fatalf("OpenOriginal() error = %v", err)
	}
	defer func() { _ = stored.Close() }()

	if count := CountPDFHighlights(ctx, stored); count != 0 {
		t.Errorf("CountPDFHighlights(stored) = %d, want 0", count)
	}
}

func countFilesInDir(t *testing.T, root string) int {
	t.Helper()
	count := 0
	if err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			count++
		}
		return nil
	}); err != nil {
		t.Fatalf("WalkDir(%q): %v", root, err)
	}
	return count
}

func TestTwoStepPDFHighlightResetAndPreserveNoDuplicate(t *testing.T) {
	ctx := context.Background()
	pdfBytes := buildHighlightedTestPDF(t)

	t.Run("initial upload then reset strips in place without creating a second book", func(t *testing.T) {
		dir := t.TempDir()
		libDir := filepath.Join(dir, "library")
		store, err := storage.NewLocalStore(libDir, filepath.Join(dir, "derived"))
		if err != nil {
			t.Fatalf("NewLocalStore() error = %v", err)
		}
		cat := newMemCatalog()
		svc := NewService(store, cat)

		first, err := svc.Ingest(ctx, "highlighted.pdf", bytes.NewReader(pdfBytes))
		if err != nil {
			t.Fatalf("first Ingest() error = %v", err)
		}
		if first.Duplicate || first.EmbeddedHighlightCount != 1 {
			t.Fatalf("first result = (dup=%v, highlights=%d), want (false, 1)", first.Duplicate, first.EmbeddedHighlightCount)
		}

		second, err := svc.IngestWithOptions(ctx, "highlighted.pdf", bytes.NewReader(pdfBytes), IngestOptions{
			StripPDFHighlights: true,
		})
		if err != nil {
			t.Fatalf("second IngestWithOptions(reset) error = %v", err)
		}
		if second.Duplicate {
			t.Errorf("second Duplicate = true, want false")
		}
		if second.Book.ID != first.Book.ID {
			t.Errorf("second Book.ID = %v, want %v (must not create duplicate book)", second.Book.ID, first.Book.ID)
		}
		if cat.created != 1 {
			t.Errorf("catalog created = %d, want 1", cat.created)
		}
		if second.EmbeddedHighlightCount != 0 {
			t.Errorf("second EmbeddedHighlightCount = %d, want 0", second.EmbeddedHighlightCount)
		}
		if second.File.SHA256 == first.File.SHA256 {
			t.Errorf("expected cleaned file SHA-256 to differ from highlighted original")
		}
		if n := countFilesInDir(t, libDir); n != 1 {
			t.Errorf("library dir file count = %d, want 1", n)
		}

		stored, err := store.OpenOriginal(ctx, second.File.StorageKey)
		if err != nil {
			t.Fatalf("OpenOriginal() error = %v", err)
		}
		defer func() { _ = stored.Close() }()
		if c := CountPDFHighlights(ctx, stored); c != 0 {
			t.Errorf("CountPDFHighlights(stored) = %d, want 0", c)
		}
	})

	t.Run("initial upload then preserve keeps single book without creating a second book", func(t *testing.T) {
		dir := t.TempDir()
		libDir := filepath.Join(dir, "library")
		store, err := storage.NewLocalStore(libDir, filepath.Join(dir, "derived"))
		if err != nil {
			t.Fatalf("NewLocalStore() error = %v", err)
		}
		cat := newMemCatalog()
		svc := NewService(store, cat)

		first, err := svc.Ingest(ctx, "highlighted.pdf", bytes.NewReader(pdfBytes))
		if err != nil {
			t.Fatalf("first Ingest() error = %v", err)
		}

		second, err := svc.IngestWithOptions(ctx, "highlighted.pdf", bytes.NewReader(pdfBytes), IngestOptions{
			PreservePDFHighlights: true,
		})
		if err != nil {
			t.Fatalf("second IngestWithOptions(preserve) error = %v", err)
		}
		if second.Duplicate {
			t.Errorf("second Duplicate = true, want false")
		}
		if second.Book.ID != first.Book.ID {
			t.Errorf("second Book.ID = %v, want %v", second.Book.ID, first.Book.ID)
		}
		if second.File.SHA256 != first.File.SHA256 {
			t.Errorf("second File.SHA256 = %s, want %s", second.File.SHA256, first.File.SHA256)
		}
		if cat.created != 1 {
			t.Errorf("catalog created = %d, want 1", cat.created)
		}
		if n := countFilesInDir(t, libDir); n != 1 {
			t.Errorf("library dir file count = %d, want 1", n)
		}
	})
}
