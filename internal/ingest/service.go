package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/google/uuid"

	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/storage"
)

// CatalogWriter defines the catalog operations required by ingest.
// This keeps cross-domain coordination behind a service interface rather than cross-package DB access.
type CatalogWriter interface {
	FindFileBySHA256(ctx context.Context, sha256Hex string) (catalog.Book, catalog.BookFile, error)
	CreateBookFromIngest(ctx context.Context, in catalog.IngestBookInput) (catalog.Book, catalog.BookFile, error)
}

// BookFileStorageUpdater is optionally implemented by CatalogWriter to replace an existing
// book file's content hash, size, and storage key in place (e.g., when stripping PDF highlights).
type BookFileStorageUpdater interface {
	ReplaceBookFileStorage(ctx context.Context, bookID, fileID uuid.UUID, sha256Hex, storageKey string, sizeBytes int64) (catalog.BookFile, error)
}

// Result describes the outcome of ingesting a book file.
type Result struct {
	Book                   catalog.Book     `json:"book"`
	File                   catalog.BookFile `json:"file"`
	Duplicate              bool             `json:"duplicate"`
	EmbeddedHighlightCount int              `json:"embedded_highlight_count"`
	PotentialDuplicates    []DuplicateMatch `json:"-"`
}

// IngestOptions configures optional upload-time transformations during ingest.
type IngestOptions struct {
	// StripPDFHighlights strips embedded highlights and markup annotations from PDF uploads
	// before hashing, deduplication, cover rendering, and storage (or updates an existing book in place).
	StripPDFHighlights bool
	// PreservePDFHighlights indicates the uploader explicitly chose to preserve embedded PDF highlights.
	PreservePDFHighlights bool
	// ForceDuplicate bypasses metadata-based duplicate detection and ingests even if a match exists.
	ForceDuplicate bool
	// WarnOnlyDuplicates runs metadata-based duplicate detection and attaches matches to
	// Result.PotentialDuplicates without blocking ingest (used by background folder watchers).
	WarnOnlyDuplicates bool
}

// Service coordinates hashing, deduplication, metadata extraction, storage, and catalog registration.
type Service struct {
	store    storage.Store
	catalog  CatalogWriter
	metadata MetadataSearcher
	logger   *slog.Logger
}

// NewService creates a new ingest Service.
func NewService(store storage.Store, cat CatalogWriter) *Service {
	return &Service{
		store:   store,
		catalog: cat,
	}
}

// WithMetadataSearcher attaches an external metadata searcher for metadata-based duplicate detection.
func (s *Service) WithMetadataSearcher(searcher MetadataSearcher, logger *slog.Logger) *Service {
	s.metadata = searcher
	if logger != nil {
		s.logger = logger
	}
	return s
}

func (s *Service) log() *slog.Logger {
	if s.logger != nil {
		return s.logger
	}
	return slog.Default()
}

// Ingest processes an uploaded or dropped book stream without mutating the original bytes.
func (s *Service) Ingest(ctx context.Context, filename string, r io.Reader) (Result, error) {
	return s.IngestWithOptions(ctx, filename, r, IngestOptions{})
}

// IngestWithOptions processes an uploaded or dropped book stream with optional transformations.
func (s *Service) IngestWithOptions(ctx context.Context, filename string, r io.Reader, opts IngestOptions) (Result, error) {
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

	// Deduplicate by raw uploaded SHA-256 before any highlight-stripping/rewriting
	// so two-step highlight prompts (initial upload followed by preserve/reset) match the existing book.
	existingBook, existingFile, err := s.catalog.FindFileBySHA256(ctx, hashHex)
	if err == nil {
		if format == "pdf" && opts.StripPDFHighlights {
			return s.stripExistingPDFFile(ctx, tmp, existingBook, existingFile)
		}
		if format == "pdf" && opts.PreservePDFHighlights {
			var embeddedHighlights int
			if _, seekErr := tmp.Seek(0, io.SeekStart); seekErr == nil {
				embeddedHighlights = CountPDFHighlights(ctx, tmp)
			}
			return Result{
				Book:                   existingBook,
				File:                   existingFile,
				Duplicate:              false,
				EmbeddedHighlightCount: embeddedHighlights,
			}, nil
		}
		return Result{
			Book:      existingBook,
			File:      existingFile,
			Duplicate: true,
		}, nil
	}
	if !errors.Is(err, catalog.ErrNotFound) {
		return Result{}, fmt.Errorf("ingest: check duplicate: %w", err)
	}

	// If requested on a brand-new upload, strip embedded PDF highlights/markup annotations
	// before hashing, cover rendering, and storing.
	if format == "pdf" && opts.StripPDFHighlights {
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			return Result{}, fmt.Errorf("ingest: rewind temp file for highlight check: %w", err)
		}
		if CountPDFHighlights(ctx, tmp) > 0 {
			if _, err := tmp.Seek(0, io.SeekStart); err != nil {
				return Result{}, fmt.Errorf("ingest: rewind temp file for highlight strip: %w", err)
			}
			cleanedTmp, err := os.CreateTemp("", "bookkeeper-ingest-clean-*.pdf")
			if err != nil {
				return Result{}, fmt.Errorf("ingest: create clean temp file: %w", err)
			}
			cleanedPath := cleanedTmp.Name()
			cleanedHasher := sha256.New()
			if err := StripPDFAnnotations(ctx, tmp, io.MultiWriter(cleanedTmp, cleanedHasher)); err != nil {
				_ = cleanedTmp.Close()
				_ = os.Remove(cleanedPath)
				return Result{}, fmt.Errorf("ingest: strip pdf highlights: %w", err)
			}
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			tmp = cleanedTmp
			tmpPath = cleanedPath
			hashHex = hex.EncodeToString(cleanedHasher.Sum(nil))

			// Check if the cleaned PDF already exists in the catalog.
			if cleanBook, cleanFile, findErr := s.catalog.FindFileBySHA256(ctx, hashHex); findErr == nil {
				return Result{
					Book:      cleanBook,
					File:      cleanFile,
					Duplicate: true,
				}, nil
			} else if !errors.Is(findErr, catalog.ErrNotFound) {
				return Result{}, fmt.Errorf("ingest: check duplicate after highlight strip: %w", findErr)
			}
		}
	}

	if err := tmp.Sync(); err != nil {
		return Result{}, fmt.Errorf("ingest: sync temp file: %w", err)
	}

	var meta ExtractedMetadata
	switch format {
	case "epub":
		meta = extractEPUBMetadata(tmpPath, filename)
	case "pdf":
		meta = extractPDFInfo(ctx, tmpPath, filename)
	default:
		meta = ExtractedMetadata{Title: fallbackTitleFromFilename(filename)}
	}
	sanitizeMetadata(&meta, fallbackTitleFromFilename(filename))

	var potentialDuplicates []DuplicateMatch
	if !opts.ForceDuplicate {
		matches, err := s.detectMetadataDuplicates(ctx, meta)
		if err != nil {
			return Result{}, err
		}
		if len(matches) > 0 {
			if !opts.WarnOnlyDuplicates {
				return Result{}, &PotentialDuplicateError{
					Matches:           matches,
					ExtractedMetadata: summarizeExtractedMetadata(meta),
				}
			}
			potentialDuplicates = matches
		}
	}

	var embeddedHighlights int
	if format == "pdf" {
		attachPDFCover(ctx, tmpPath, filename, &meta)
		if _, seekErr := tmp.Seek(0, io.SeekStart); seekErr == nil {
			embeddedHighlights = CountPDFHighlights(ctx, tmp)
		}
	}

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
		PotentialDuplicates:    potentialDuplicates,
	}, nil
}

func (s *Service) stripExistingPDFFile(ctx context.Context, src io.ReadSeeker, existingBook catalog.Book, existingFile catalog.BookFile) (Result, error) {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return Result{}, fmt.Errorf("ingest: rewind pdf for highlight check: %w", err)
	}
	if CountPDFHighlights(ctx, src) == 0 {
		return Result{
			Book:                   existingBook,
			File:                   existingFile,
			Duplicate:              false,
			EmbeddedHighlightCount: 0,
		}, nil
	}

	updater, ok := s.catalog.(BookFileStorageUpdater)
	if !ok {
		return Result{}, fmt.Errorf("ingest: catalog does not support replacing book file storage")
	}

	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return Result{}, fmt.Errorf("ingest: rewind pdf for highlight strip: %w", err)
	}

	cleanedTmp, err := os.CreateTemp("", "bookkeeper-ingest-clean-*.pdf")
	if err != nil {
		return Result{}, fmt.Errorf("ingest: create clean temp file: %w", err)
	}
	cleanedPath := cleanedTmp.Name()
	defer func() {
		_ = cleanedTmp.Close()
		_ = os.Remove(cleanedPath)
	}()

	cleanedHasher := sha256.New()
	if err := StripPDFAnnotations(ctx, src, io.MultiWriter(cleanedTmp, cleanedHasher)); err != nil {
		return Result{}, fmt.Errorf("ingest: strip pdf highlights: %w", err)
	}

	cleanedHashHex := hex.EncodeToString(cleanedHasher.Sum(nil))
	if _, err := cleanedTmp.Seek(0, io.SeekStart); err != nil {
		return Result{}, fmt.Errorf("ingest: rewind cleaned pdf: %w", err)
	}

	newStorageKey, newSize, err := s.store.PutOriginal(ctx, cleanedHashHex, existingFile.Format, cleanedTmp)
	if err != nil {
		return Result{}, fmt.Errorf("ingest: store cleaned pdf: %w", err)
	}

	updatedFile, err := updater.ReplaceBookFileStorage(ctx, existingBook.ID, existingFile.ID, cleanedHashHex, newStorageKey, newSize)
	if err != nil {
		return Result{}, fmt.Errorf("ingest: update book file after highlight strip: %w", err)
	}

	if existingFile.StorageKey != newStorageKey {
		_ = s.store.DeleteOriginal(ctx, existingFile.StorageKey)
	}
	_ = s.store.DeleteDerived(ctx, fmt.Sprintf("clean/%s.pdf", existingFile.SHA256))

	for i := range existingBook.Files {
		if existingBook.Files[i].ID == updatedFile.ID {
			existingBook.Files[i] = updatedFile
			break
		}
	}

	return Result{
		Book:                   existingBook,
		File:                   updatedFile,
		Duplicate:              false,
		EmbeddedHighlightCount: 0,
	}, nil
}
