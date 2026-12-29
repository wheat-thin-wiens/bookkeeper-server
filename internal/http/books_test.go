package http

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"bookkeeper-server/internal/auth"
	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/ingest"
	"bookkeeper-server/internal/storage"
)

type stubCatalog struct {
	book catalog.Book
	file catalog.BookFile
}

func (s *stubCatalog) ListBooks(_ context.Context, p catalog.ListBooksParams) (catalog.ListBooksResult, error) {
	return catalog.ListBooksResult{
		Items:  []catalog.Book{s.book},
		Total:  1,
		Limit:  p.Limit,
		Offset: p.Offset,
	}, nil
}

func (s *stubCatalog) GetBook(_ context.Context, id uuid.UUID) (catalog.Book, error) {
	if id != s.book.ID {
		return catalog.Book{}, catalog.ErrNotFound
	}
	return s.book, nil
}

func (s *stubCatalog) UpdateBook(_ context.Context, id uuid.UUID, in catalog.UpdateBookInput) (catalog.Book, error) {
	if id != s.book.ID {
		return catalog.Book{}, catalog.ErrNotFound
	}
	if in.Title != nil {
		s.book.Title = *in.Title
	}
	return s.book, nil
}

func (s *stubCatalog) DeleteBook(_ context.Context, id uuid.UUID) error {
	if id != s.book.ID {
		return catalog.ErrNotFound
	}
	return nil
}

func (s *stubCatalog) GetBookFile(_ context.Context, bookID, fileID uuid.UUID) (catalog.BookFile, error) {
	if bookID != s.book.ID || fileID != s.file.ID {
		return catalog.BookFile{}, catalog.ErrNotFound
	}
	return s.file, nil
}

type stubIngest struct {
	res      ingest.Result
	err      error
	lastOpts ingest.IngestOptions
}

func (s *stubIngest) Ingest(_ context.Context, _ string, _ io.Reader) (ingest.Result, error) {
	s.lastOpts = ingest.IngestOptions{}
	return s.res, s.err
}

func (s *stubIngest) IngestWithOptions(_ context.Context, _ string, _ io.Reader, opts ingest.IngestOptions) (ingest.Result, error) {
	s.lastOpts = opts
	return s.res, s.err
}

func TestBookEndpointsAndRangeStreaming(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dir := t.TempDir()
	store, err := storage.NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore() error = %v", err)
	}

	payload := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])

	storageKey, size, err := store.PutOriginal(context.Background(), hash, "epub", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("PutOriginal() error = %v", err)
	}

	bookID := uuid.New()
	fileID := uuid.New()
	bookFile := catalog.BookFile{
		ID:               fileID,
		BookID:           bookID,
		SHA256:           hash,
		Format:           "epub",
		MimeType:         "application/epub+zip",
		SizeBytes:        size,
		OriginalFilename: "sample.epub",
		StorageKey:       storageKey,
		CreatedAt:        time.Now().UTC(),
	}
	book := catalog.Book{
		ID:        bookID,
		Title:     "Sample Book",
		SortTitle: "Sample Book",
		Authors:   []catalog.Author{},
		Tags:      []string{},
		Files:     []catalog.BookFile{bookFile},
	}

	cat := &stubCatalog{book: book, file: bookFile}
	ing := &stubIngest{res: ingest.Result{Book: book, File: bookFile, Duplicate: false}}

	r := NewRouter(Dependencies{
		Logger:  discardLogger(),
		Catalog: cat,
		Ingest:  ing,
		Store:   store,
	})

	t.Run("GET /api/v1/books", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/books?limit=10&offset=0", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
		var out catalog.ListBooksResult
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.Total != 1 || len(out.Items) != 1 {
			t.Errorf("got total=%d items=%d, want 1/1", out.Total, len(out.Items))
		}
	})

	t.Run("POST /api/v1/books upload", func(t *testing.T) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, err := mw.CreateFormFile("file", "sample.epub")
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		_, _ = part.Write(payload)
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/books", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusCreated, rec.Body.String())
		}
	})

	t.Run("POST /api/v1/books upload with highlights=reset strips PDF highlights", func(t *testing.T) {
		ing := &stubIngest{res: ingest.Result{Book: book, File: bookFile}}
		resetRouter := NewRouter(Dependencies{
			Catalog: &stubCatalog{book: book, file: bookFile},
			Ingest:  ing,
			Store:   store,
		})

		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, err := mw.CreateFormFile("file", "sample.pdf")
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		_, _ = part.Write(payload)
		if err := mw.WriteField("highlights", "reset"); err != nil {
			t.Fatalf("WriteField: %v", err)
		}
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/books", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		resetRouter.ServeHTTP(rec, req)

		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusCreated, rec.Body.String())
		}
		if !ing.lastOpts.StripPDFHighlights {
			t.Errorf("StripPDFHighlights = false, want true")
		}
	})

	t.Run("POST /api/v1/books upload with highlights=preserve sets PreservePDFHighlights", func(t *testing.T) {
		ing := &stubIngest{res: ingest.Result{Book: book, File: bookFile}}
		preserveRouter := NewRouter(Dependencies{
			Logger:  discardLogger(),
			Catalog: &stubCatalog{book: book, file: bookFile},
			Ingest:  ing,
			Store:   store,
		})

		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, err := mw.CreateFormFile("file", "sample.pdf")
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		_, _ = part.Write(payload)
		if err := mw.WriteField("highlights", "preserve"); err != nil {
			t.Fatalf("WriteField: %v", err)
		}
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/books", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		preserveRouter.ServeHTTP(rec, req)

		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusCreated, rec.Body.String())
		}
		if !ing.lastOpts.PreservePDFHighlights {
			t.Errorf("PreservePDFHighlights = false, want true")
		}
	})

	t.Run("POST /api/v1/books returns 409 Conflict on PotentialDuplicateError and accepts force=true", func(t *testing.T) {
		dupIng := &stubIngest{
			err: &ingest.PotentialDuplicateError{
				Matches: []ingest.DuplicateMatch{
					{
						Book:        book,
						MatchReason: ingest.MatchReasonISBN13,
					},
				},
				ExtractedMetadata: ingest.ExtractedMetadataSummary{
					Title:   "Sample Book",
					Authors: []string{},
				},
			},
		}
		dupRouter := NewRouter(Dependencies{
			Logger:  discardLogger(),
			Catalog: &stubCatalog{book: book, file: bookFile},
			Ingest:  dupIng,
			Store:   store,
		})

		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, err := mw.CreateFormFile("file", "sample.pdf")
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		_, _ = part.Write(payload)
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/books", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		dupRouter.ServeHTTP(rec, req)

		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusConflict, rec.Body.String())
		}
		var conflict potentialDuplicateResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &conflict); err != nil {
			t.Fatalf("unmarshal 409 body: %v", err)
		}
		if conflict.Code != "potential_duplicate" || len(conflict.Matches) != 1 || conflict.Matches[0].Book.ID != book.ID {
			t.Errorf("unexpected 409 conflict payload: %+v", conflict)
		}

		// Invalid force field returns 400 Bad Request.
		var badBody bytes.Buffer
		bmw := multipart.NewWriter(&badBody)
		bpart, _ := bmw.CreateFormFile("file", "sample.pdf")
		_, _ = bpart.Write(payload)
		_ = bmw.WriteField("force", "not-a-bool")
		_ = bmw.Close()

		badReq := httptest.NewRequest(http.MethodPost, "/api/v1/books", &badBody)
		badReq.Header.Set("Content-Type", bmw.FormDataContentType())
		badRec := httptest.NewRecorder()
		dupRouter.ServeHTTP(badRec, badReq)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("invalid force status = %d, want 400; body=%s", badRec.Code, badRec.Body.String())
		}

		// force=true forwards ForceDuplicate=true to IngestWithOptions.
		dupIng.err = nil
		dupIng.res = ingest.Result{Book: book, File: bookFile}
		var forceBody bytes.Buffer
		fmw := multipart.NewWriter(&forceBody)
		fpart, _ := fmw.CreateFormFile("file", "sample.pdf")
		_, _ = fpart.Write(payload)
		_ = fmw.WriteField("force", "true")
		_ = fmw.Close()

		forceReq := httptest.NewRequest(http.MethodPost, "/api/v1/books", &forceBody)
		forceReq.Header.Set("Content-Type", fmw.FormDataContentType())
		forceRec := httptest.NewRecorder()
		dupRouter.ServeHTTP(forceRec, forceReq)
		if forceRec.Code != http.StatusCreated {
			t.Fatalf("force=true status = %d, want 201; body=%s", forceRec.Code, forceRec.Body.String())
		}
		if !dupIng.lastOpts.ForceDuplicate {
			t.Errorf("ForceDuplicate = false, want true")
		}
	})

	t.Run("GET /api/v1/books/:id/files/:fileId supports Range and ETag", func(t *testing.T) {
		url := "/api/v1/books/" + bookID.String() + "/files/" + fileID.String()

		// Partial range request
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Range", "bytes=0-9")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusPartialContent {
			t.Fatalf("Range status = %d, want %d", rec.Code, http.StatusPartialContent)
		}
		if rec.Body.String() != "0123456789" {
			t.Errorf("Range body = %q, want %q", rec.Body.String(), "0123456789")
		}
		etag := rec.Header().Get("ETag")
		if etag != `"`+hash+`"` {
			t.Errorf("ETag = %q, want %q", etag, `"`+hash+`"`)
		}

		// Conditional If-None-Match request
		req2 := httptest.NewRequest(http.MethodGet, url, nil)
		req2.Header.Set("If-None-Match", etag)
		rec2 := httptest.NewRecorder()
		r.ServeHTTP(rec2, req2)

		if rec2.Code != http.StatusNotModified {
			t.Fatalf("If-None-Match status = %d, want %d", rec2.Code, http.StatusNotModified)
		}

		// Explicit ?download=true returns attachment with original human-readable filename
		dlReq := httptest.NewRequest(http.MethodGet, url+"?download=true", nil)
		dlRec := httptest.NewRecorder()
		r.ServeHTTP(dlRec, dlReq)
		if dlRec.Code != http.StatusOK {
			t.Fatalf("download status = %d, want 200", dlRec.Code)
		}
		if got := dlRec.Header().Get("Content-Disposition"); got != "attachment; filename=sample.epub" {
			t.Errorf("Content-Disposition = %q, want %q", got, "attachment; filename=sample.epub")
		}
	})

	t.Run("PATCH /api/v1/books/:id", func(t *testing.T) {
		url := "/api/v1/books/" + bookID.String()

		req := httptest.NewRequest(http.MethodPatch, url, bytes.NewBufferString(`{"title":"Updated Title"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PATCH status = %d, want %d", rec.Code, http.StatusOK)
		}
	})

	t.Run("DELETE /api/v1/books/:id requires admin", func(t *testing.T) {
		url := "/api/v1/books/" + bookID.String()

		// Non-admin receives 403 Forbidden
		userRouter := NewRouter(Dependencies{
			Logger:  discardLogger(),
			Auth:    &stubAuth{user: auth.User{ID: uuid.New(), Username: "reader", Role: auth.RoleUser}, sessionToken: "user-sess"},
			Catalog: &stubCatalog{book: book, file: bookFile},
			Ingest:  &stubIngest{res: ingest.Result{Book: book, File: bookFile}},
			Store:   store,
		})
		userReq := httptest.NewRequest(http.MethodDelete, url, nil)
		userReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "user-sess"})
		userRec := httptest.NewRecorder()
		userRouter.ServeHTTP(userRec, userReq)
		if userRec.Code != http.StatusForbidden {
			t.Fatalf("non-admin DELETE status = %d, want %d; body=%s", userRec.Code, http.StatusForbidden, userRec.Body.String())
		}

		// Admin receives 204 No Content
		adminRouter := NewRouter(Dependencies{
			Logger:  discardLogger(),
			Auth:    &stubAuth{user: auth.User{ID: uuid.New(), Username: "admin", Role: auth.RoleAdmin}, sessionToken: "admin-sess"},
			Catalog: &stubCatalog{book: book, file: bookFile},
			Ingest:  &stubIngest{res: ingest.Result{Book: book, File: bookFile}},
			Store:   store,
		})
		adminReq := httptest.NewRequest(http.MethodDelete, url, nil)
		adminReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "admin-sess"})
		adminRec := httptest.NewRecorder()
		adminRouter.ServeHTTP(adminRec, adminReq)
		if adminRec.Code != http.StatusNoContent {
			t.Fatalf("admin DELETE status = %d, want %d; body=%s", adminRec.Code, http.StatusNoContent, adminRec.Body.String())
		}
	})
}

func TestInternalServerErrorLogging(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dir := t.TempDir()
	store, err := storage.NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore() error = %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelError}))

	r := NewRouter(Dependencies{
		Logger:  logger,
		Catalog: &stubCatalog{},
		Ingest:  &stubIngest{err: errors.New("ingest: store original: permission denied")},
		Store:   store,
	})

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "sample.epub")
	if err != nil {
		t.Fatalf("CreateFormFile() error = %v", err)
	}
	_, _ = part.Write([]byte("epub-bytes"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/books", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d (body: %s)", rec.Code, http.StatusInternalServerError, rec.Body.String())
	}

	logged := logBuf.String()
	for _, want := range []string{"method=POST", "path=/api/v1/books", "permission denied"} {
		if !strings.Contains(logged, want) {
			t.Errorf("error log %q missing %q", logged, want)
		}
	}
}
