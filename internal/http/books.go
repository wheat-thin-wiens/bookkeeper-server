package http

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/ingest"
	"bookkeeper-server/internal/metadata"
	"bookkeeper-server/internal/storage"
)

// CatalogService is the narrow interface required by HTTP book handlers.
type CatalogService interface {
	ListBooks(ctx context.Context, params catalog.ListBooksParams) (catalog.ListBooksResult, error)
	GetBook(ctx context.Context, id uuid.UUID) (catalog.Book, error)
	UpdateBook(ctx context.Context, id uuid.UUID, in catalog.UpdateBookInput) (catalog.Book, error)
	DeleteBook(ctx context.Context, id uuid.UUID) error
	GetBookFile(ctx context.Context, bookID, fileID uuid.UUID) (catalog.BookFile, error)
}

// CoverUpdater is optionally implemented by CatalogService to persist updated cover paths.
type CoverUpdater interface {
	SetBookCover(ctx context.Context, id uuid.UUID, coverPath string) (catalog.Book, error)
}

// CoverFetcher is optionally implemented by MetadataService to fetch external cover URLs.
type CoverFetcher interface {
	FetchCover(ctx context.Context, rawURL string) ([]byte, string, error)
}

// IngestService is the narrow interface required by HTTP upload handlers.
type IngestService interface {
	Ingest(ctx context.Context, filename string, r io.Reader) (ingest.Result, error)
}

type bookHandler struct {
	catalog      CatalogService
	coverUpdater CoverUpdater
	coverFetcher CoverFetcher
	ingest       IngestService
	store        storage.Store
}

func registerBookRoutes(v1 *gin.RouterGroup, deps Dependencies) {
	if deps.Catalog == nil || deps.Ingest == nil || deps.Store == nil {
		return
	}

	h := &bookHandler{
		catalog: deps.Catalog,
		ingest:  deps.Ingest,
		store:   deps.Store,
	}
	if cu, ok := deps.Catalog.(CoverUpdater); ok {
		h.coverUpdater = cu
	}
	if cf, ok := deps.Metadata.(CoverFetcher); ok {
		h.coverFetcher = cf
	}

	books := v1.Group("/books")
	books.GET("", h.listBooks)
	books.POST("", h.uploadBook)
	books.GET("/:id", h.getBook)
	books.PATCH("/:id", h.updateBook)
	books.DELETE("/:id", h.deleteBook)
	books.GET("/:id/files/:fileId", h.downloadBookFile)
	books.GET("/:id/cover", h.getBookCover)
	if h.coverUpdater != nil {
		books.PUT("/:id/cover", h.setBookCover)
	}
}

func (h *bookHandler) listBooks(c *gin.Context) {
	limit, err := parseOptionalInt32(c.Query("limit"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid limit parameter")
		return
	}
	offset, err := parseOptionalInt32(c.Query("offset"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid offset parameter")
		return
	}

	res, err := h.catalog.ListBooks(c.Request.Context(), catalog.ListBooksParams{
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, res)
}

func (h *bookHandler) uploadBook(c *gin.Context) {
	fh, err := c.FormFile("file")
	if err != nil {
		writeError(c, http.StatusBadRequest, "missing multipart form field 'file'")
		return
	}

	f, err := fh.Open()
	if err != nil {
		writeError(c, http.StatusBadRequest, "failed to read uploaded file")
		return
	}
	defer func() { _ = f.Close() }()

	res, err := h.ingest.Ingest(c.Request.Context(), fh.Filename, f)
	if err != nil {
		writeDomainError(c, err)
		return
	}

	status := http.StatusCreated
	if res.Duplicate {
		status = http.StatusOK
	}
	c.JSON(status, res)
}

func (h *bookHandler) getBook(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}

	book, err := h.catalog.GetBook(c.Request.Context(), id)
	if err != nil {
		writeDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, book)
}

func (h *bookHandler) updateBook(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}

	var input catalog.UpdateBookInput
	if err := c.ShouldBindJSON(&input); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}

	book, err := h.catalog.UpdateBook(c.Request.Context(), id, input)
	if err != nil {
		writeDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, book)
}

func (h *bookHandler) deleteBook(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}

	if err := h.catalog.DeleteBook(c.Request.Context(), id); err != nil {
		writeDomainError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

func (h *bookHandler) downloadBookFile(c *gin.Context) {
	bookID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}
	fileID, err := uuid.Parse(c.Param("fileId"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid file id")
		return
	}

	bookFile, err := h.catalog.GetBookFile(c.Request.Context(), bookID, fileID)
	if err != nil {
		writeDomainError(c, err)
		return
	}

	f, err := h.store.OpenOriginal(c.Request.Context(), bookFile.StorageKey)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	defer func() { _ = f.Close() }()

	modTime := bookFile.CreatedAt
	if info, statErr := f.Stat(); statErr == nil {
		modTime = info.ModTime()
	}

	c.Header("ETag", fmt.Sprintf("%q", bookFile.SHA256))
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	if bookFile.MimeType != "" {
		c.Header("Content-Type", bookFile.MimeType)
	}
	dispType := "inline"
	if dl := c.Query("download"); dl == "1" || dl == "true" {
		dispType = "attachment"
	}
	disposition := mime.FormatMediaType(dispType, map[string]string{
		"filename": filepath.Base(bookFile.OriginalFilename),
	})
	if disposition != "" {
		c.Header("Content-Disposition", disposition)
	}

	http.ServeContent(c.Writer, c.Request, bookFile.OriginalFilename, modTime, f)
}

func (h *bookHandler) getBookCover(c *gin.Context) {
	bookID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}

	book, err := h.catalog.GetBook(c.Request.Context(), bookID)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	if book.CoverPath == nil || *book.CoverPath == "" {
		writeError(c, http.StatusNotFound, "cover not found")
		return
	}

	f, err := h.store.OpenDerived(c.Request.Context(), *book.CoverPath)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	defer func() { _ = f.Close() }()

	modTime := time.Time{}
	if info, statErr := f.Stat(); statErr == nil {
		modTime = info.ModTime()
	}

	c.Header("ETag", fmt.Sprintf("%q", filepath.Base(*book.CoverPath)))
	c.Header("Cache-Control", "private, max-age=86400")

	http.ServeContent(c.Writer, c.Request, filepath.Base(*book.CoverPath), modTime, f)
}

type setCoverURLRequest struct {
	CoverURL string `json:"cover_url"`
}

func (h *bookHandler) setBookCover(c *gin.Context) {
	bookID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid book id")
		return
	}

	var data []byte
	var ext string

	if strings.HasPrefix(c.ContentType(), "multipart/form-data") {
		fh, err := c.FormFile("file")
		if err != nil {
			writeError(c, http.StatusBadRequest, "missing multipart form field 'file'")
			return
		}
		f, err := fh.Open()
		if err != nil {
			writeError(c, http.StatusBadRequest, "failed to read uploaded cover")
			return
		}
		data, err = io.ReadAll(io.LimitReader(f, metadata.MaxCoverBytes+1))
		_ = f.Close()
		if err != nil {
			writeError(c, http.StatusBadRequest, "failed to read uploaded cover")
			return
		}
		ext, err = metadata.DetectImageExt(data)
		if err != nil {
			writeError(c, http.StatusBadRequest, err.Error())
			return
		}
	} else {
		if h.coverFetcher == nil {
			writeError(c, http.StatusServiceUnavailable, "remote cover fetching is not configured")
			return
		}
		var req setCoverURLRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			writeError(c, http.StatusBadRequest, "invalid request body")
			return
		}
		data, ext, err = h.coverFetcher.FetchCover(c.Request.Context(), req.CoverURL)
		if err != nil {
			if errors.Is(err, metadata.ErrInvalidCoverURL) || errors.Is(err, metadata.ErrInvalidCoverImage) {
				writeError(c, http.StatusBadRequest, err.Error())
				return
			}
			writeError(c, http.StatusBadGateway, "failed to fetch cover image")
			return
		}
	}

	coverKey := fmt.Sprintf("covers/%s.%s", bookID.String(), ext)
	if _, err := h.store.PutDerived(c.Request.Context(), coverKey, bytes.NewReader(data)); err != nil {
		writeDomainError(c, err)
		return
	}

	book, err := h.coverUpdater.SetBookCover(c.Request.Context(), bookID, coverKey)
	if err != nil {
		writeDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, book)
}

func parseOptionalInt32(raw string) (int32, error) {
	if raw == "" {
		return 0, nil
	}
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return 0, err
	}
	return int32(v), nil
}

func writeError(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"error": message})
}

func writeDomainError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, catalog.ErrNotFound), errors.Is(err, storage.ErrNotFound):
		writeError(c, http.StatusNotFound, "not found")
	case errors.Is(err, catalog.ErrConflict):
		writeError(c, http.StatusConflict, err.Error())
	case errors.Is(err, catalog.ErrInvalidInput), errors.Is(err, ingest.ErrEmptyFile):
		writeError(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, ingest.ErrUnsupportedFormat):
		writeError(c, http.StatusUnsupportedMediaType, "unsupported book format (expected .epub or .pdf)")
	default:
		writeError(c, http.StatusInternalServerError, "internal server error")
	}
}
