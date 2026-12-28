package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/storage"
)

// CatalogWriter defines the catalog operations required by ingest.
// This keeps cross-domain coordination behind a service interface rather than cross-package DB access.
type CatalogWriter interface {
	FindFileBySHA256(ctx context.Context, sha256Hex string) (catalog.Book, catalog.BookFile, error)
	CreateBookFromIngest(ctx context.Context, in catalog.IngestBookInput) (catalog.Book, catalog.BookFile, error)
}

// Result describes the outcome of ingesting a book file.
type Result struct {
	Book                   catalog.Book     `json:"book"`
	File                   catalog.BookFile `json:"file"`
	Duplicate              bool             `json:"duplicate"`
	EmbeddedHighlightCount int              `json:"embedded_highlight_count"`
}

// Service coordinates hashing, deduplication, metadata extraction, storage, and catalog registration.
type Service struct {
	store   storage.Store
	catalog CatalogWriter
}

// NewService creates a new ingest Service.
func NewService(store storage.Store, cat CatalogWriter) *Service {
	return &Service{
		store:   store,
		catalog: cat,
	}
}

// Ingest processes an uploaded or dropped book stream without mutating the original bytes.
func (s *Service) Ingest(ctx context.Context, filename string, r io.Reader) (Result, error) {
	format, mimeType, err := detectFormat(filename)
	if err != nil {
		return Result{}, err
	}

	tmp, err := os.CreateTemp("", "bookkeeper-ingest-*."+format)
	if err != nil {
		return Result{}, fmt.Errorf("ingest: create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}()

	hasher := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, hasher), r)
	if err != nil {
		return Result{}, fmt.Errorf("ingest: buffer upload: %w", err)
	}
	if size == 0 {
		return Result{}, ErrEmptyFile
	}

	hashHex := hex.EncodeToString(hasher.Sum(nil))

	// Deduplicate by SHA-256 before touching storage or creating catalog rows.
	existingBook, existingFile, err := s.catalog.FindFileBySHA256(ctx, hashHex)
	if err == nil {
		return Result{
			Book:      existingBook,
			File:      existingFile,
			Duplicate: true,
		}, nil
	}
	if !errors.Is(err, catalog.ErrNotFound) {
		return Result{}, fmt.Errorf("ingest: check duplicate: %w", err)
	}

	if err := tmp.Sync(); err != nil {
		return Result{}, fmt.Errorf("ingest: sync temp file: %w", err)
	}

	var meta ExtractedMetadata
	var embeddedHighlights int
	switch format {
	case "epub":
		meta = extractEPUBMetadata(tmpPath, filename)
	case "pdf":
		meta = extractPDFMetadata(ctx, tmpPath, filename)
		if _, seekErr := tmp.Seek(0, io.SeekStart); seekErr == nil {
			embeddedHighlights = CountPDFHighlights(ctx, tmp)
		}
	default:
		meta = ExtractedMetadata{Title: fallbackTitleFromFilename(filename)}
	}
	sanitizeMetadata(&meta, fallbackTitleFromFilename(filename))

	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return Result{}, fmt.Errorf("ingest: rewind temp file: %w", err)
	}

	storageKey, storedSize, err := s.store.PutOriginal(ctx, hashHex, format, tmp)
	if err != nil {
		return Result{}, fmt.Errorf("ingest: store original: %w", err)
	}

	var coverPath *string
	if len(meta.CoverData) > 0 && meta.CoverExt != "" {
		key := fmt.Sprintf("covers/%s.%s", hashHex, meta.CoverExt)
		if _, err := s.store.PutDerived(ctx, key, bytes.NewReader(meta.CoverData)); err == nil {
			coverPath = &key
		}
	}

	originalFilename := sanitizeText(filepath.Base(filename))
	if originalFilename == "" {
		originalFilename = hashHex + "." + format
	}

	book, file, err := s.catalog.CreateBookFromIngest(ctx, catalog.IngestBookInput{
		Title:            meta.Title,
		Subtitle:         meta.Subtitle,
		Description:      meta.Description,
		Publisher:        meta.Publisher,
		PublishedDate:    meta.PublishedDate,
		Language:         meta.Language,
		ISBN10:           meta.ISBN10,
		ISBN13:           meta.ISBN13,
		CoverPath:        coverPath,
		Authors:          meta.Authors,
		Tags:             meta.Tags,
		SHA256:           hashHex,
		Format:           format,
		MimeType:         mimeType,
		SizeBytes:        storedSize,
		OriginalFilename: originalFilename,
		StorageKey:       storageKey,
		PageCount:        meta.PageCount,
	})
	if err != nil {
		return Result{}, fmt.Errorf("ingest: persist catalog entry: %w", err)
	}

	return Result{
		Book:                   book,
		File:                   file,
		Duplicate:              false,
		EmbeddedHighlightCount: embeddedHighlights,
	}, nil
}
