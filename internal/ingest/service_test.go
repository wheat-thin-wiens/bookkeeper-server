package ingest

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/storage"
)

type memCatalog struct {
	bySHA map[string]struct {
		book catalog.Book
		file catalog.BookFile
	}
	created int
}

func newMemCatalog() *memCatalog {
	return &memCatalog{
		bySHA: make(map[string]struct {
			book catalog.Book
			file catalog.BookFile
		}),
	}
}

func (m *memCatalog) FindFileBySHA256(_ context.Context, sha256Hex string) (catalog.Book, catalog.BookFile, error) {
	entry, ok := m.bySHA[sha256Hex]
	if !ok {
		return catalog.Book{}, catalog.BookFile{}, catalog.ErrNotFound
	}
	return entry.book, entry.file, nil
}

func (m *memCatalog) CreateBookFromIngest(_ context.Context, in catalog.IngestBookInput) (catalog.Book, catalog.BookFile, error) {
	m.created++
	bookID := uuid.New()
	file := catalog.BookFile{
		ID:               uuid.New(),
		BookID:           bookID,
		SHA256:           in.SHA256,
		Format:           in.Format,
		MimeType:         in.MimeType,
		SizeBytes:        in.SizeBytes,
		OriginalFilename: in.OriginalFilename,
		StorageKey:       in.StorageKey,
		PageCount:        in.PageCount,
	}
	authors := make([]catalog.Author, 0, len(in.Authors))
	for _, a := range in.Authors {
		authors = append(authors, catalog.Author{ID: uuid.New(), Name: a, SortName: catalog.SortAuthorName(a), Role: "author"})
	}
	book := catalog.Book{
		ID:        bookID,
		Title:     in.Title,
		SortTitle: catalog.SortTitle(in.Title),
		Publisher: in.Publisher,
		ISBN10:    in.ISBN10,
		ISBN13:    in.ISBN13,
		HasCover:  in.CoverPath != nil,
		CoverPath: in.CoverPath,
		Authors:   authors,
		Tags:      in.Tags,
		Files:     []catalog.BookFile{file},
	}
	m.bySHA[in.SHA256] = struct {
		book catalog.Book
		file catalog.BookFile
	}{book: book, file: file}
	return book, file, nil
}

func (m *memCatalog) ReplaceBookFileStorage(_ context.Context, bookID, fileID uuid.UUID, sha256Hex, storageKey string, sizeBytes int64) (catalog.BookFile, error) {
	for oldSHA, entry := range m.bySHA {
		if entry.book.ID == bookID && entry.file.ID == fileID {
			delete(m.bySHA, oldSHA)
			entry.file.SHA256 = sha256Hex
			entry.file.StorageKey = storageKey
			entry.file.SizeBytes = sizeBytes
			for i := range entry.book.Files {
				if entry.book.Files[i].ID == fileID {
					entry.book.Files[i] = entry.file
				}
			}
			m.bySHA[sha256Hex] = entry
			return entry.file, nil
		}
	}
	return catalog.BookFile{}, catalog.ErrNotFound
}

func (m *memCatalog) FindCandidateBooks(_ context.Context, q catalog.CandidateBookQuery) ([]catalog.Book, error) {
	seen := make(map[uuid.UUID]struct{})
	var out []catalog.Book

	for _, entry := range m.bySHA {
		book := entry.book
		if _, ok := seen[book.ID]; ok {
			continue
		}

		matched := false
		if isbn10 := normalizeISBNPtr(book.ISBN10, 10); isbn10 != "" && containsString(q.ISBN10s, isbn10) {
			matched = true
		}
		if !matched {
			if isbn13 := normalizeISBNPtr(book.ISBN13, 13); isbn13 != "" && containsString(q.ISBN13s, isbn13) {
				matched = true
			}
		}
		if !matched {
			exact, base := normalizedBookTitleKeys(book)
			if anyStringOverlap(exact, q.NormalizedTitles) || (base != "" && containsString(q.NormalizedTitles, base)) {
				matched = true
			}
		}

		if matched {
			seen[book.ID] = struct{}{}
			out = append(out, book)
		}
	}

	return out, nil
}

func buildTestEPUB(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	files := map[string][]byte{
		"META-INF/container.xml": []byte(`<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>`),
		"OEBPS/content.opf": []byte(`<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>The Left Hand of Darkness</dc:title>
    <dc:creator>Ursula K. Le Guin</dc:creator>
    <dc:publisher>Ace Books</dc:publisher>
    <dc:identifier>urn:isbn:978-0-441-47812-5</dc:identifier>
    <dc:subject>Science Fiction</dc:subject>
  </metadata>
  <manifest>
    <item id="cover-img" href="images/cover.jpg" media-type="image/jpeg" properties="cover-image"/>
  </manifest>
</package>`),
		"OEBPS/images/cover.jpg": []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10},
	}

	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestIngestEPUBAndDedup(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore() error = %v", err)
	}

	cat := newMemCatalog()
	svc := NewService(store, cat)
	epubBytes := buildTestEPUB(t)

	res, err := svc.Ingest(context.Background(), "left-hand.epub", bytes.NewReader(epubBytes))
	if err != nil {
		t.Fatalf("Ingest() error = %v", err)
	}
	if res.Duplicate {
		t.Fatal("first Ingest() Duplicate = true, want false")
	}
	if res.Book.Title != "The Left Hand of Darkness" {
		t.Errorf("Title = %q, want %q", res.Book.Title, "The Left Hand of Darkness")
	}
	if len(res.Book.Authors) != 1 || res.Book.Authors[0].Name != "Ursula K. Le Guin" {
		t.Errorf("Authors = %+v, want Ursula K. Le Guin", res.Book.Authors)
	}
	if res.Book.ISBN13 == nil || *res.Book.ISBN13 != "9780441478125" {
		t.Errorf("ISBN13 = %v, want 9780441478125", res.Book.ISBN13)
	}
	if !res.Book.HasCover || res.Book.CoverPath == nil {
		t.Fatalf("expected extracted cover to be stored")
	}

	// Verify cover was actually written to derived storage.
	cf, err := store.OpenDerived(context.Background(), *res.Book.CoverPath)
	if err != nil {
		t.Fatalf("OpenDerived(cover) error = %v", err)
	}
	_ = cf.Close()

	// Second ingest with identical bytes should deduplicate.
	res2, err := svc.Ingest(context.Background(), "duplicate-name.epub", bytes.NewReader(epubBytes))
	if err != nil {
		t.Fatalf("second Ingest() error = %v", err)
	}
	if !res2.Duplicate {
		t.Fatal("second Ingest() Duplicate = false, want true")
	}
	if res2.Book.ID != res.Book.ID {
		t.Errorf("duplicate Book.ID = %v, want %v", res2.Book.ID, res.Book.ID)
	}
	if cat.created != 1 {
		t.Errorf("catalog created count = %d, want 1", cat.created)
	}
}

func TestIngestValidationErrors(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore() error = %v", err)
	}
	svc := NewService(store, newMemCatalog())

	if _, err := svc.Ingest(context.Background(), "notes.txt", bytes.NewReader([]byte("hi"))); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("unsupported format error = %v, want ErrUnsupportedFormat", err)
	}
	if _, err := svc.Ingest(context.Background(), "empty.epub", bytes.NewReader(nil)); !errors.Is(err, ErrEmptyFile) {
		t.Errorf("empty file error = %v, want ErrEmptyFile", err)
	}
}

func TestSanitizeMetadata(t *testing.T) {
	sub := "Sub\x00title"
	desc := "Caf\xe9\x00 notes"
	onlyNul := "\x00\x00 "
	meta := ExtractedMetadata{
		Title:       "\x00\xff\xfe",
		Subtitle:    &sub,
		Description: &desc,
		Publisher:   &onlyNul,
		Authors:     []string{"Alice\x00 Smith", "\x00", "Bob\xe9"},
		Tags:        []string{"go\x00lang", "\xff"},
	}

	sanitizeMetadata(&meta, "Fallback Title")

	if meta.Title != "Fallback Title" {
		t.Errorf("Title = %q, want %q", meta.Title, "Fallback Title")
	}
	if meta.Subtitle == nil || *meta.Subtitle != "Subtitle" {
		t.Errorf("Subtitle = %v, want %q", meta.Subtitle, "Subtitle")
	}
	if meta.Description == nil || *meta.Description != "Caf notes" {
		t.Errorf("Description = %v, want %q", meta.Description, "Caf notes")
	}
	if meta.Publisher != nil {
		t.Errorf("Publisher = %q, want nil", *meta.Publisher)
	}
	if len(meta.Authors) != 2 || meta.Authors[0] != "Alice Smith" || meta.Authors[1] != "Bob" {
		t.Errorf("Authors = %#v, want [Alice Smith Bob]", meta.Authors)
	}
	if len(meta.Tags) != 1 || meta.Tags[0] != "golang" {
		t.Errorf("Tags = %#v, want [golang]", meta.Tags)
	}
}
