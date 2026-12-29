//go:build integration

package http_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	"bookkeeper-server/internal/auth"
	"bookkeeper-server/internal/catalog"
	apphttp "bookkeeper-server/internal/http"
	"bookkeeper-server/internal/ingest"
	"bookkeeper-server/internal/metadata"
	"bookkeeper-server/internal/reading"
	"bookkeeper-server/internal/search"
	"bookkeeper-server/internal/storage"
	"bookkeeper-server/internal/testutil"
)

func buildSampleEPUB(t *testing.T, coverBytes []byte) []byte {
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
    <dc:title>The Dispossessed</dc:title>
    <dc:creator>Ursula K. Le Guin</dc:creator>
    <dc:identifier>urn:isbn:978-0-06-105488-4</dc:identifier>
    <dc:subject>Science Fiction</dc:subject>
  </metadata>
  <manifest>
    <item id="cover" href="cover.jpg" media-type="image/jpeg" properties="cover-image"/>
  </manifest>
</package>`),
		"OEBPS/cover.jpg": coverBytes,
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

func buildSamplePDF(t *testing.T) []byte {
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
	writeObj(4, "<< /Length 28 >>\nstream\n0.2 0.4 0.8 rg 20 20 260 360 re f\nendstream")
	writeObj(5, `<< /Title (Go Systems Programming) /Author (Jane Doe) >>`)

	xrefOffset := buf.Len()
	_, _ = fmt.Fprintf(&buf, "xref\n0 %d\n", len(offsets)+1)
	buf.WriteString("0000000000 65535 f \n")
	for _, off := range offsets {
		_, _ = fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	_, _ = fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R /Info 5 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefOffset)
	return buf.Bytes()
}

func multipartUpload(t *testing.T, filename string, content []byte) (*http.Request, error) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(content); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/books", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req, nil
}

func TestEndToEndBooksAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)

	pool := testutil.NewTestDB(t)
	dir := t.TempDir()
	store, err := storage.NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore() error = %v", err)
	}

	authSvc := auth.NewService(pool)
	catSvc := catalog.NewService(pool)
	ingSvc := ingest.NewService(store, catSvc)
	readSvc := reading.NewService(pool)
	searchSvc := search.NewService(pool, catSvc)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	router := apphttp.NewRouter(apphttp.Dependencies{
		Logger:  logger,
		DB:      pool,
		Auth:    authSvc,
		Catalog: catSvc,
		Ingest:  ingSvc,
		Reading: readSvc,
		Search:  searchSvc,
		Store:   store,
	})

	// 1. /readyz checks live Postgres without requiring auth
	readyRec := httptest.NewRecorder()
	router.ServeHTTP(readyRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if readyRec.Code != http.StatusOK {
		t.Fatalf("GET /readyz = %d, want 200", readyRec.Code)
	}

	// 1b. Unauthenticated access to /api/v1/books must be rejected
	unauthRec := httptest.NewRecorder()
	router.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/api/v1/books", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/v1/books = %d, want 401", unauthRec.Code)
	}

	// 1c. Initial admin setup returns a session cookie
	setupReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", bytes.NewBufferString(`{"username":"admin","password":"testpassword123"}`))
	setupReq.Header.Set("Content-Type", "application/json")
	setupRec := httptest.NewRecorder()
	router.ServeHTTP(setupRec, setupReq)
	if setupRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/auth/setup = %d, want 201; body=%s", setupRec.Code, setupRec.Body.String())
	}
	cookies := setupRec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected session cookie from /api/v1/auth/setup")
	}
	sessionCookie := cookies[0]

	doAuthed := func(req *http.Request) *httptest.ResponseRecorder {
		req.AddCookie(sessionCookie)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 2. Upload EPUB with cover
	coverBytes := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	epubBytes := buildSampleEPUB(t, coverBytes)

	uploadReq, err := multipartUpload(t, "dispossessed.epub", epubBytes)
	if err != nil {
		t.Fatalf("multipartUpload: %v", err)
	}
	uploadRec := doAuthed(uploadReq)
	if uploadRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/books (epub) = %d, want 201; body=%s", uploadRec.Code, uploadRec.Body.String())
	}

	var first ingest.Result
	if err := json.Unmarshal(uploadRec.Body.Bytes(), &first); err != nil {
		t.Fatalf("unmarshal upload response: %v", err)
	}
	if first.Duplicate {
		t.Fatalf("first upload Duplicate = true, want false")
	}
	if first.Book.Title != "The Dispossessed" || !first.Book.HasCover {
		t.Errorf("unexpected book metadata: %+v", first.Book)
	}

	// 3. Re-uploading identical bytes deduplicates via Postgres UNIQUE sha256 lookup
	dupReq, err := multipartUpload(t, "dispossessed-copy.epub", epubBytes)
	if err != nil {
		t.Fatalf("multipartUpload(dup): %v", err)
	}
	dupRec := doAuthed(dupReq)
	if dupRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/books (dup) = %d, want 200; body=%s", dupRec.Code, dupRec.Body.String())
	}
	var dup ingest.Result
	if err := json.Unmarshal(dupRec.Body.Bytes(), &dup); err != nil {
		t.Fatalf("unmarshal dup response: %v", err)
	}
	if !dup.Duplicate || dup.Book.ID != first.Book.ID {
		t.Errorf("duplicate response = %+v, want Duplicate=true Book.ID=%v", dup, first.Book.ID)
	}

	// 4. Upload a valid PDF and verify metadata, page_count, and rendered cover
	pdfBytes := buildSamplePDF(t)
	pdfReq, err := multipartUpload(t, "go_systems.pdf", pdfBytes)
	if err != nil {
		t.Fatalf("multipartUpload(pdf): %v", err)
	}
	pdfRec := doAuthed(pdfReq)
	if pdfRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/books (pdf) = %d, want 201; body=%s", pdfRec.Code, pdfRec.Body.String())
	}
	var pdfRes ingest.Result
	if err := json.Unmarshal(pdfRec.Body.Bytes(), &pdfRes); err != nil {
		t.Fatalf("unmarshal pdf response: %v", err)
	}
	if pdfRes.Book.Title != "Go Systems Programming" {
		t.Errorf("PDF title = %q, want %q", pdfRes.Book.Title, "Go Systems Programming")
	}
	if pdfRes.File.PageCount == nil || *pdfRes.File.PageCount != 1 {
		t.Errorf("PDF page_count = %v, want 1", pdfRes.File.PageCount)
	}
	if _, err := exec.LookPath("pdftoppm"); err == nil {
		if !pdfRes.Book.HasCover {
			t.Errorf("PDF HasCover = false, want true")
		}
		pdfCoverRec := doAuthed(httptest.NewRequest(http.MethodGet, "/api/v1/books/"+pdfRes.Book.ID.String()+"/cover", nil))
		if pdfCoverRec.Code != http.StatusOK {
			t.Fatalf("GET PDF cover = %d, want 200", pdfCoverRec.Code)
		}
		if b := pdfCoverRec.Body.Bytes(); len(b) < 2 || b[0] != 0xff || b[1] != 0xd8 {
			t.Errorf("PDF cover is not a valid JPEG")
		}
	}

	// 5. List books returns both (also verify Bearer API token auth)
	tokReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/tokens", bytes.NewBufferString(`{"name":"integration-test"}`))
	tokReq.Header.Set("Content-Type", "application/json")
	tokRec := doAuthed(tokReq)
	if tokRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/auth/tokens = %d, want 201", tokRec.Code)
	}
	var createdTok auth.CreatedAPIToken
	if err := json.Unmarshal(tokRec.Body.Bytes(), &createdTok); err != nil {
		t.Fatalf("unmarshal token: %v", err)
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/books", nil)
	listReq.Header.Set("Authorization", "Bearer "+createdTok.Token)
	listRec := httptest.NewRecorder()
	router.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/books (bearer) = %d, want 200", listRec.Code)
	}
	var listRes catalog.ListBooksResult
	if err := json.Unmarshal(listRec.Body.Bytes(), &listRes); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if listRes.Total != 2 || len(listRes.Items) != 2 {
		t.Errorf("list total=%d items=%d, want 2/2", listRes.Total, len(listRes.Items))
	}

	// 6. Stream PDF with Range and ETag
	fileURL := "/api/v1/books/" + pdfRes.Book.ID.String() + "/files/" + pdfRes.File.ID.String()
	rangeReq := httptest.NewRequest(http.MethodGet, fileURL, nil)
	rangeReq.Header.Set("Range", "bytes=0-7")
	rangeRec := doAuthed(rangeReq)
	if rangeRec.Code != http.StatusPartialContent {
		t.Fatalf("Range GET %s = %d, want 206", fileURL, rangeRec.Code)
	}
	if rangeRec.Body.String() != "%PDF-1.4" {
		t.Errorf("Range body = %q, want %q", rangeRec.Body.String(), "%PDF-1.4")
	}

	etag := rangeRec.Header().Get("ETag")
	condReq := httptest.NewRequest(http.MethodGet, fileURL, nil)
	condReq.Header.Set("If-None-Match", etag)
	condRec := doAuthed(condReq)
	if condRec.Code != http.StatusNotModified {
		t.Fatalf("If-None-Match GET %s = %d, want 304", fileURL, condRec.Code)
	}

	// 6b. Stream clean (annotation-stripped) derived PDF via ?clean=true
	cleanRec := doAuthed(httptest.NewRequest(http.MethodGet, fileURL+"?clean=true", nil))
	if cleanRec.Code != http.StatusOK {
		t.Fatalf("GET %s?clean=true = %d, want 200", fileURL, cleanRec.Code)
	}
	if !bytes.HasPrefix(cleanRec.Body.Bytes(), []byte("%PDF-")) {
		t.Errorf("clean PDF response did not start with %%PDF-")
	}

	// 7. Fetch extracted EPUB cover, then replace it via PUT /api/v1/books/:id/cover
	coverURL := "/api/v1/books/" + first.Book.ID.String() + "/cover"
	coverRec := doAuthed(httptest.NewRequest(http.MethodGet, coverURL, nil))
	if coverRec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", coverURL, coverRec.Code)
	}
	if !bytes.Equal(coverRec.Body.Bytes(), coverBytes) {
		t.Errorf("cover bytes mismatch")
	}

	newPNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d}
	var coverBody bytes.Buffer
	cmw := multipart.NewWriter(&coverBody)
	cpart, err := cmw.CreateFormFile("file", "custom.png")
	if err != nil {
		t.Fatalf("CreateFormFile(cover): %v", err)
	}
	_, _ = cpart.Write(newPNG)
	_ = cmw.Close()
	putCoverReq := httptest.NewRequest(http.MethodPut, coverURL, &coverBody)
	putCoverReq.Header.Set("Content-Type", cmw.FormDataContentType())
	putCoverRec := doAuthed(putCoverReq)
	if putCoverRec.Code != http.StatusOK {
		t.Fatalf("PUT %s = %d, want 200; body=%s", coverURL, putCoverRec.Code, putCoverRec.Body.String())
	}
	replacedCoverRec := doAuthed(httptest.NewRequest(http.MethodGet, coverURL, nil))
	if replacedCoverRec.Code != http.StatusOK || !bytes.Equal(replacedCoverRec.Body.Bytes(), newPNG) {
		t.Errorf("GET replaced cover = (%d, %x), want (200, %x)", replacedCoverRec.Code, replacedCoverRec.Body.Bytes(), newPNG)
	}

	// 8. PATCH book metadata
	bookURL := "/api/v1/books/" + pdfRes.Book.ID.String()
	patchReq := httptest.NewRequest(http.MethodPatch, bookURL, bytes.NewBufferString(`{"title":"Go Systems Programming (2nd Ed)","tags":["golang","systems"]}`))
	patchReq.Header.Set("Content-Type", "application/json")
	patchRec := doAuthed(patchReq)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH %s = %d, want 200; body=%s", bookURL, patchRec.Code, patchRec.Body.String())
	}

	// 8b. Reading progress, bookmarks, and annotations
	progReq := httptest.NewRequest(http.MethodPut, bookURL+"/progress", bytes.NewBufferString(`{"page":1,"progress":0.5}`))
	progReq.Header.Set("Content-Type", "application/json")
	progRec := doAuthed(progReq)
	if progRec.Code != http.StatusOK {
		t.Fatalf("PUT %s/progress = %d, want 200; body=%s", bookURL, progRec.Code, progRec.Body.String())
	}
	getProgRec := doAuthed(httptest.NewRequest(http.MethodGet, bookURL+"/progress", nil))
	if getProgRec.Code != http.StatusOK {
		t.Fatalf("GET %s/progress = %d, want 200", bookURL, getProgRec.Code)
	}

	bmReq := httptest.NewRequest(http.MethodPost, bookURL+"/bookmarks", bytes.NewBufferString(`{"page":1,"label":"Chapter 1"}`))
	bmReq.Header.Set("Content-Type", "application/json")
	bmRec := doAuthed(bmReq)
	if bmRec.Code != http.StatusCreated {
		t.Fatalf("POST %s/bookmarks = %d, want 201; body=%s", bookURL, bmRec.Code, bmRec.Body.String())
	}

	annReq := httptest.NewRequest(http.MethodPost, bookURL+"/annotations", bytes.NewBufferString(`{"page":1,"note":"Key concept"}`))
	annReq.Header.Set("Content-Type", "application/json")
	annRec := doAuthed(annReq)
	if annRec.Code != http.StatusCreated {
		t.Fatalf("POST %s/annotations = %d, want 201; body=%s", bookURL, annRec.Code, annRec.Body.String())
	}

	// 8c. Full-text search matches updated tags/title
	searchRec := doAuthed(httptest.NewRequest(http.MethodGet, "/api/v1/search?q=golang", nil))
	if searchRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/search?q=golang = %d, want 200; body=%s", searchRec.Code, searchRec.Body.String())
	}
	var searchRes search.Result
	if err := json.Unmarshal(searchRec.Body.Bytes(), &searchRes); err != nil {
		t.Fatalf("unmarshal search result: %v", err)
	}
	if searchRes.Total != 1 || len(searchRes.Items) != 1 || searchRes.Items[0].Book.ID != pdfRes.Book.ID {
		t.Errorf("search result = %+v, want pdf book", searchRes)
	}

	// 8d. Series & Shelves endpoints
	serReq := httptest.NewRequest(http.MethodPost, "/api/v1/series", bytes.NewBufferString(`{"name":"Systems Series"}`))
	serReq.Header.Set("Content-Type", "application/json")
	serRec := doAuthed(serReq)
	if serRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/series = %d, want 201; body=%s", serRec.Code, serRec.Body.String())
	}

	shelfReq := httptest.NewRequest(http.MethodPost, "/api/v1/shelves", bytes.NewBufferString(`{"name":"Work Reference"}`))
	shelfReq.Header.Set("Content-Type", "application/json")
	shelfRec := doAuthed(shelfReq)
	if shelfRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/shelves = %d, want 201; body=%s", shelfRec.Code, shelfRec.Body.String())
	}
	var createdShelf catalog.Shelf
	if err := json.Unmarshal(shelfRec.Body.Bytes(), &createdShelf); err != nil {
		t.Fatalf("unmarshal shelf: %v", err)
	}
	addRec := doAuthed(httptest.NewRequest(http.MethodPut, "/api/v1/shelves/"+createdShelf.ID.String()+"/books/"+pdfRes.Book.ID.String(), nil))
	if addRec.Code != http.StatusNoContent {
		t.Fatalf("PUT /api/v1/shelves/:id/books/:bookId = %d, want 204", addRec.Code)
	}

	authorsRec := doAuthed(httptest.NewRequest(http.MethodGet, "/api/v1/authors", nil))
	if authorsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/authors = %d, want 200", authorsRec.Code)
	}
	tagsRec := doAuthed(httptest.NewRequest(http.MethodGet, "/api/v1/tags", nil))
	if tagsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/tags = %d, want 200", tagsRec.Code)
	}

	// 8e. OPDS 1.2 feeds (Basic auth challenge on 401, Atom XML feeds with acquisition links)
	opdsUnauth := httptest.NewRecorder()
	router.ServeHTTP(opdsUnauth, httptest.NewRequest(http.MethodGet, "/opds", nil))
	if opdsUnauth.Code != http.StatusUnauthorized || opdsUnauth.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("unauthenticated GET /opds = (%d, %q), want (401, Basic realm)", opdsUnauth.Code, opdsUnauth.Header().Get("WWW-Authenticate"))
	}

	opdsReq := httptest.NewRequest(http.MethodGet, "/opds/books", nil)
	opdsReq.SetBasicAuth("admin", createdTok.Token)
	opdsRec := httptest.NewRecorder()
	router.ServeHTTP(opdsRec, opdsReq)
	if opdsRec.Code != http.StatusOK {
		t.Fatalf("GET /opds/books = %d, want 200", opdsRec.Code)
	}
	if !bytes.Contains(opdsRec.Body.Bytes(), []byte(`rel="http://opds-spec.org/acquisition"`)) {
		t.Errorf("OPDS /opds/books missing acquisition link: %s", opdsRec.Body.String())
	}

	// 9. DELETE book removes catalog record while leaving immutable original intact on disk
	delRec := doAuthed(httptest.NewRequest(http.MethodDelete, bookURL, nil))
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE %s = %d, want 204", bookURL, delRec.Code)
	}

	getAfterDel := doAuthed(httptest.NewRequest(http.MethodGet, bookURL, nil))
	if getAfterDel.Code != http.StatusNotFound {
		t.Fatalf("GET after DELETE = %d, want 404", getAfterDel.Code)
	}

	origKey := pdfRes.File.SHA256[:2] + "/" + pdfRes.File.SHA256 + ".pdf"
	origFile, err := store.OpenOriginal(context.Background(), origKey)
	if err != nil {
		t.Fatalf("expected immutable original to remain in storage after catalog delete: %v", err)
	}
	_ = origFile.Close()
}

func buildHighlightedSamplePDF(t *testing.T) []byte {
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
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 400] /Annots [4 0 R] >>`)
	writeObj(4, `<< /Type /Annot /Subtype /Highlight /Rect [20 300 120 340] /C [1 1 0] /Contents (Important note) >>`)
	writeObj(5, `<< /Title (Highlighted Book) /Author (Test Author) >>`)

	xrefOffset := buf.Len()
	_, _ = fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		_, _ = fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	_, _ = fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R /Info 5 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefOffset)
	return buf.Bytes()
}

func multipartUploadWithHighlights(t *testing.T, filename string, content []byte, highlights string) (*http.Request, error) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(content); err != nil {
		return nil, err
	}
	if highlights != "" {
		if err := mw.WriteField("highlights", highlights); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/books", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req, nil
}

func countLibraryFiles(t *testing.T, libDir string) int {
	t.Helper()
	n := 0
	if err := filepath.WalkDir(libDir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			n++
		}
		return nil
	}); err != nil {
		t.Fatalf("WalkDir(%q): %v", libDir, err)
	}
	return n
}

func TestTwoStepHighlightUploadNoDuplicateBook(t *testing.T) {
	gin.SetMode(gin.TestMode)

	setupEnv := func(t *testing.T) (*gin.Engine, *storage.LocalStore, string, func(*http.Request) *httptest.ResponseRecorder) {
		t.Helper()
		pool := testutil.NewTestDB(t)
		dir := t.TempDir()
		libDir := filepath.Join(dir, "library")
		store, err := storage.NewLocalStore(libDir, filepath.Join(dir, "derived"))
		if err != nil {
			t.Fatalf("NewLocalStore: %v", err)
		}

		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		authSvc := auth.NewService(pool)
		catSvc := catalog.NewService(pool)
		ingSvc := ingest.NewService(store, catSvc)
		readSvc := reading.NewService(pool).WithPDFImporter(catSvc, store, logger)

		router := apphttp.NewRouter(apphttp.Dependencies{
			Logger:  logger,
			DB:      pool,
			Auth:    authSvc,
			Catalog: catSvc,
			Ingest:  ingSvc,
			Reading: readSvc,
			Store:   store,
		})

		setupReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", bytes.NewBufferString(`{"username":"admin","password":"password123"}`))
		setupReq.Header.Set("Content-Type", "application/json")
		setupRec := httptest.NewRecorder()
		router.ServeHTTP(setupRec, setupReq)
		if setupRec.Code != http.StatusCreated {
			t.Fatalf("POST /api/v1/auth/setup = %d, want 201", setupRec.Code)
		}
		var sessionCookie *http.Cookie
		for _, c := range setupRec.Result().Cookies() {
			if c.Name == "bookkeeper_session" {
				sessionCookie = c
			}
		}
		if sessionCookie == nil {
			t.Fatalf("missing session cookie")
		}
		doAuthed := func(req *http.Request) *httptest.ResponseRecorder {
			req.AddCookie(sessionCookie)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			return rec
		}
		return router, store, libDir, doAuthed
	}

	pdfBytes := buildHighlightedSamplePDF(t)

	t.Run("upload without highlights then upload with highlights=reset", func(t *testing.T) {
		_, store, libDir, doAuthed := setupEnv(t)

		req1, err := multipartUploadWithHighlights(t, "highlighted.pdf", pdfBytes, "")
		if err != nil {
			t.Fatalf("multipartUploadWithHighlights(1): %v", err)
		}
		rec1 := doAuthed(req1)
		if rec1.Code != http.StatusCreated {
			t.Fatalf("first upload = %d, want 201; body=%s", rec1.Code, rec1.Body.String())
		}
		var res1 ingest.Result
		if err := json.Unmarshal(rec1.Body.Bytes(), &res1); err != nil {
			t.Fatalf("unmarshal res1: %v", err)
		}
		if res1.Duplicate || res1.EmbeddedHighlightCount != 1 {
			t.Fatalf("res1 = (dup=%v, highlights=%d), want (false, 1)", res1.Duplicate, res1.EmbeddedHighlightCount)
		}

		req2, err := multipartUploadWithHighlights(t, "highlighted.pdf", pdfBytes, "reset")
		if err != nil {
			t.Fatalf("multipartUploadWithHighlights(2): %v", err)
		}
		rec2 := doAuthed(req2)
		if rec2.Code != http.StatusCreated && rec2.Code != http.StatusOK {
			t.Fatalf("second upload(reset) = %d, want 2xx; body=%s", rec2.Code, rec2.Body.String())
		}
		var res2 ingest.Result
		if err := json.Unmarshal(rec2.Body.Bytes(), &res2); err != nil {
			t.Fatalf("unmarshal res2: %v", err)
		}
		if res2.Duplicate {
			t.Errorf("res2.Duplicate = true, want false")
		}
		if res2.Book.ID != res1.Book.ID {
			t.Errorf("res2.Book.ID = %v, want %v (duplicate book created)", res2.Book.ID, res1.Book.ID)
		}
		if res2.EmbeddedHighlightCount != 0 {
			t.Errorf("res2.EmbeddedHighlightCount = %d, want 0", res2.EmbeddedHighlightCount)
		}
		if res2.File.SHA256 == res1.File.SHA256 {
			t.Errorf("expected reset upload to strip PDF and update SHA-256")
		}

		// Assert only 1 book in DB
		listRec := doAuthed(httptest.NewRequest(http.MethodGet, "/api/v1/books", nil))
		var list catalog.ListBooksResult
		if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
			t.Fatalf("unmarshal list: %v", err)
		}
		if list.Total != 1 || len(list.Items) != 1 {
			t.Fatalf("list books = (total=%d, len=%d), want (1, 1)", list.Total, len(list.Items))
		}

		// Assert only 1 file in library directory and 0 embedded highlights
		if n := countLibraryFiles(t, libDir); n != 1 {
			t.Errorf("library directory file count = %d, want 1", n)
		}
		f, err := store.OpenOriginal(context.Background(), res2.File.StorageKey)
		if err != nil {
			t.Fatalf("OpenOriginal: %v", err)
		}
		defer func() { _ = f.Close() }()
		if c := ingest.CountPDFHighlights(context.Background(), f); c != 0 {
			t.Errorf("CountPDFHighlights(stored) = %d, want 0", c)
		}

		// Assert 0 annotations in DB
		annRec := doAuthed(httptest.NewRequest(http.MethodGet, "/api/v1/books/"+res1.Book.ID.String()+"/annotations", nil))
		var anns struct {
			Items []reading.Annotation `json:"items"`
		}
		if err := json.Unmarshal(annRec.Body.Bytes(), &anns); err != nil {
			t.Fatalf("unmarshal annotations: %v", err)
		}
		if len(anns.Items) != 0 {
			t.Errorf("annotations = %d, want 0", len(anns.Items))
		}
	})

	t.Run("upload without highlights then upload with highlights=preserve", func(t *testing.T) {
		_, _, libDir, doAuthed := setupEnv(t)

		req1, err := multipartUploadWithHighlights(t, "highlighted.pdf", pdfBytes, "")
		if err != nil {
			t.Fatalf("multipartUploadWithHighlights(1): %v", err)
		}
		rec1 := doAuthed(req1)
		if rec1.Code != http.StatusCreated {
			t.Fatalf("first upload = %d, want 201; body=%s", rec1.Code, rec1.Body.String())
		}
		var res1 ingest.Result
		if err := json.Unmarshal(rec1.Body.Bytes(), &res1); err != nil {
			t.Fatalf("unmarshal res1: %v", err)
		}

		req2, err := multipartUploadWithHighlights(t, "highlighted.pdf", pdfBytes, "preserve")
		if err != nil {
			t.Fatalf("multipartUploadWithHighlights(2): %v", err)
		}
		rec2 := doAuthed(req2)
		if rec2.Code != http.StatusCreated && rec2.Code != http.StatusOK {
			t.Fatalf("second upload(preserve) = %d, want 2xx; body=%s", rec2.Code, rec2.Body.String())
		}
		var res2 ingest.Result
		if err := json.Unmarshal(rec2.Body.Bytes(), &res2); err != nil {
			t.Fatalf("unmarshal res2: %v", err)
		}
		if res2.Duplicate {
			t.Errorf("res2.Duplicate = true, want false")
		}
		if res2.Book.ID != res1.Book.ID {
			t.Errorf("res2.Book.ID = %v, want %v (duplicate book created)", res2.Book.ID, res1.Book.ID)
		}
		if res2.File.SHA256 != res1.File.SHA256 {
			t.Errorf("res2.File.SHA256 = %s, want %s", res2.File.SHA256, res1.File.SHA256)
		}

		// Assert only 1 book in DB and 1 file on disk
		listRec := doAuthed(httptest.NewRequest(http.MethodGet, "/api/v1/books", nil))
		var list catalog.ListBooksResult
		if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
			t.Fatalf("unmarshal list: %v", err)
		}
		if list.Total != 1 || len(list.Items) != 1 {
			t.Fatalf("list books = (total=%d, len=%d), want (1, 1)", list.Total, len(list.Items))
		}
		if n := countLibraryFiles(t, libDir); n != 1 {
			t.Errorf("library directory file count = %d, want 1", n)
		}

		// Assert embedded highlight was imported once
		annRec := doAuthed(httptest.NewRequest(http.MethodGet, "/api/v1/books/"+res1.Book.ID.String()+"/annotations", nil))
		var anns struct {
			Items []reading.Annotation `json:"items"`
		}
		if err := json.Unmarshal(annRec.Body.Bytes(), &anns); err != nil {
			t.Fatalf("unmarshal annotations: %v", err)
		}
		if len(anns.Items) != 1 {
			t.Errorf("annotations = %d, want 1", len(anns.Items))
		}
	})
}

type mockMetadataProvider struct {
	suggestions []metadata.Suggestion
}

func (m *mockMetadataProvider) Name() string { return "mock" }

func (m *mockMetadataProvider) Search(_ context.Context, _ metadata.Query) ([]metadata.Suggestion, error) {
	return m.suggestions, nil
}

func multipartUploadWithFields(t *testing.T, filename string, content []byte, fields map[string]string) (*http.Request, error) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(content); err != nil {
		return nil, err
	}
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/books", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req, nil
}

func TestEndToEndMetadataDuplicateDetection(t *testing.T) {
	gin.SetMode(gin.TestMode)

	pool := testutil.NewTestDB(t)
	dir := t.TempDir()
	libDir := filepath.Join(dir, "library")
	store, err := storage.NewLocalStore(libDir, filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore(): %v", err)
	}

	isbn13 := "9780441172719"
	authSvc := auth.NewService(pool)
	catSvc := catalog.NewService(pool)
	metaSvc := metadata.NewService(catSvc, &mockMetadataProvider{
		suggestions: []metadata.Suggestion{
			{
				Provider:   "openlibrary",
				ExternalID: "/works/OL893415W",
				Title:      "Dune",
				Authors:    []string{"Frank Herbert"},
				ISBN13:     &isbn13,
			},
		},
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ingSvc := ingest.NewService(store, catSvc).WithMetadataSearcher(metaSvc, logger)

	router := apphttp.NewRouter(apphttp.Dependencies{
		Logger:   logger,
		DB:       pool,
		Auth:     authSvc,
		Catalog:  catSvc,
		Ingest:   ingSvc,
		Metadata: metaSvc,
		Store:    store,
	})

	setupReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", bytes.NewBufferString(`{"username":"admin","password":"password123"}`))
	setupReq.Header.Set("Content-Type", "application/json")
	setupRec := httptest.NewRecorder()
	router.ServeHTTP(setupRec, setupReq)
	if setupRec.Code != http.StatusCreated {
		t.Fatalf("setup = %d, want 201; body=%s", setupRec.Code, setupRec.Body.String())
	}
	cookie := setupRec.Result().Cookies()[0]
	doAuthed := func(req *http.Request) *httptest.ResponseRecorder {
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Upload initial PDF.
	pdf1 := buildSamplePDF(t)
	req1, err := multipartUpload(t, "initial.pdf", pdf1)
	if err != nil {
		t.Fatalf("multipartUpload(1): %v", err)
	}
	rec1 := doAuthed(req1)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("first upload = %d, want 201; body=%s", rec1.Code, rec1.Body.String())
	}
	var first ingest.Result
	if err := json.Unmarshal(rec1.Body.Bytes(), &first); err != nil {
		t.Fatalf("unmarshal first: %v", err)
	}

	// 2. Edit the book's metadata in Bookkeeper (as a user would after applying metadata suggestions).
	patchBody := `{"title":"Dune: Deluxe Edition","authors":["Frank Herbert"],"isbn_13":"978-0-441-17271-9"}`
	patchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/books/"+first.Book.ID.String(), bytes.NewBufferString(patchBody))
	patchReq.Header.Set("Content-Type", "application/json")
	patchRec := doAuthed(patchReq)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH book = %d, want 200; body=%s", patchRec.Code, patchRec.Body.String())
	}

	// 3. Upload a different PDF (different SHA-256) of the same book; external metadata lookup matches the edited book.
	pdf2 := append(bytes.Clone(pdf1), []byte("\n% second copy with different sha256\n")...)
	req2, err := multipartUpload(t, "dune_reupload.pdf", pdf2)
	if err != nil {
		t.Fatalf("multipartUpload(2): %v", err)
	}
	rec2 := doAuthed(req2)
	if rec2.Code != http.StatusConflict {
		t.Fatalf("duplicate upload = %d, want 409; body=%s", rec2.Code, rec2.Body.String())
	}

	var conflict struct {
		Error             string                          `json:"error"`
		Code              string                          `json:"code"`
		Matches           []ingest.DuplicateMatch         `json:"matches"`
		ExtractedMetadata ingest.ExtractedMetadataSummary `json:"extracted_metadata"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &conflict); err != nil {
		t.Fatalf("unmarshal 409 conflict: %v", err)
	}
	if conflict.Code != "potential_duplicate" {
		t.Errorf("conflict.Code = %q, want potential_duplicate", conflict.Code)
	}
	if len(conflict.Matches) != 1 || conflict.Matches[0].Book.ID != first.Book.ID {
		t.Fatalf("conflict.Matches = %+v, want single match for %v", conflict.Matches, first.Book.ID)
	}
	if conflict.Matches[0].MatchReason != ingest.MatchReasonISBN13 {
		t.Errorf("MatchReason = %q, want %q", conflict.Matches[0].MatchReason, ingest.MatchReasonISBN13)
	}

	// Ensure nothing was persisted on 409 Conflict.
	listRec := doAuthed(httptest.NewRequest(http.MethodGet, "/api/v1/books", nil))
	var list catalog.ListBooksResult
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if list.Total != 1 {
		t.Fatalf("list.Total after 409 = %d, want 1", list.Total)
	}
	if n := countLibraryFiles(t, libDir); n != 1 {
		t.Fatalf("library file count after 409 = %d, want 1", n)
	}

	// 4. User confirms and re-uploads with force=true -> 201 Created.
	req3, err := multipartUploadWithFields(t, "dune_reupload.pdf", pdf2, map[string]string{"force": "true"})
	if err != nil {
		t.Fatalf("multipartUploadWithFields(force): %v", err)
	}
	rec3 := doAuthed(req3)
	if rec3.Code != http.StatusCreated {
		t.Fatalf("forced upload = %d, want 201; body=%s", rec3.Code, rec3.Body.String())
	}

	listRec2 := doAuthed(httptest.NewRequest(http.MethodGet, "/api/v1/books", nil))
	var list2 catalog.ListBooksResult
	if err := json.Unmarshal(listRec2.Body.Bytes(), &list2); err != nil {
		t.Fatalf("unmarshal list2: %v", err)
	}
	if list2.Total != 2 {
		t.Fatalf("list.Total after force=true = %d, want 2", list2.Total)
	}
}
