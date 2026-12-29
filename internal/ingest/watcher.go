package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/google/uuid"

	"bookkeeper-server/internal/jobs"
)

// JobKindIngestFile is the background job kind for ingesting a book file from disk.
const JobKindIngestFile = "ingest_file"

var (
	contentAddressedPathRe = regexp.MustCompile(`^[0-9a-f]{2}/[0-9a-f]{64}\.[a-z0-9]{1,16}$`)
	contentAddressedBaseRe = regexp.MustCompile(`^[0-9a-f]{64}\.[a-z0-9]{1,16}$`)
)

// IngestFilePayload is the JSON payload for a JobKindIngestFile background job.
type IngestFilePayload struct {
	Path string `json:"path"`
}

// JobEnqueuer abstracts enqueuing background jobs (satisfied by *jobs.Worker).
type JobEnqueuer interface {
	Enqueue(ctx context.Context, kind string, payload any, dedupeKey string) (uuid.UUID, bool, error)
}

// NewIngestFileHandler returns a jobs.HandlerFunc that ingests a dropped book file at payload.Path
// into immutable content-addressed storage and removes the dropped source file once safely stored.
func NewIngestFileHandler(svc *Service, logger *slog.Logger) jobs.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}

	return func(ctx context.Context, raw json.RawMessage) error {
		var payload IngestFilePayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			return fmt.Errorf("ingest job: unmarshal payload: %w", err)
		}
		if strings.TrimSpace(payload.Path) == "" {
			return nil
		}

		// Never consume files that already look like content-addressed immutable originals.
		if contentAddressedBaseRe.MatchString(strings.ToLower(filepath.Base(payload.Path))) {
			return nil
		}

		f, err := os.Open(payload.Path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				logger.Debug("skipping ingest job for missing file", slog.String("path", payload.Path))
				return nil
			}
			return fmt.Errorf("ingest job: open %q: %w", payload.Path, err)
		}

		res, err := svc.IngestWithOptions(ctx, filepath.Base(payload.Path), f, IngestOptions{
			WarnOnlyDuplicates: true,
		})
		_ = f.Close()
		if err != nil {
			if errors.Is(err, ErrEmptyFile) || errors.Is(err, ErrUnsupportedFormat) {
				logger.Warn("skipping uningestible file", slog.String("path", payload.Path), slog.Any("error", err))
				return nil
			}
			return err
		}

		// Safely consumed into content-addressed storage + Postgres; remove the dropped source copy.
		if rmErr := os.Remove(payload.Path); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			logger.Warn("ingested file but failed to remove dropped copy",
				slog.String("path", payload.Path),
				slog.Any("error", rmErr),
			)
		}

		if res.Duplicate {
			logger.Info("watched file already ingested (duplicate sha256); removed dropped copy",
				slog.String("path", payload.Path),
				slog.String("book_id", res.Book.ID.String()),
			)
		} else {
			if len(res.PotentialDuplicates) > 0 {
				matchedIDs := make([]string, 0, len(res.PotentialDuplicates))
				matchedTitles := make([]string, 0, len(res.PotentialDuplicates))
				for _, m := range res.PotentialDuplicates {
					matchedIDs = append(matchedIDs, m.Book.ID.String())
					matchedTitles = append(matchedTitles, m.Book.Title)
				}
				logger.Warn("ingested watched book despite potential metadata duplicate(s) already in library",
					slog.String("path", payload.Path),
					slog.String("book_id", res.Book.ID.String()),
					slog.String("title", res.Book.Title),
					slog.Any("matched_book_ids", matchedIDs),
					slog.Any("matched_titles", matchedTitles),
				)
			} else {
				logger.Info("ingested watched book file",
					slog.String("path", payload.Path),
					slog.String("book_id", res.Book.ID.String()),
					slog.String("title", res.Book.Title),
				)
			}
		}
		return nil
	}
}

// Watcher watches a directory (BOOKKEEPER_LIBRARY_DIR) for newly added PDFs/EPUBs
// and enqueues ingest jobs while ignoring dotfiles and content-addressed storage paths.
type Watcher struct {
	rootDir  string
	enqueuer JobEnqueuer
	logger   *slog.Logger
	debounce time.Duration
}

// NewWatcher creates a filesystem watcher for rootDir.
func NewWatcher(rootDir string, enqueuer JobEnqueuer, logger *slog.Logger) (*Watcher, error) {
	if strings.TrimSpace(rootDir) == "" {
		return nil, errors.New("ingest: watcher rootDir is required")
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("ingest: resolve watcher rootDir: %w", err)
	}
	if err := os.MkdirAll(absRoot, 0o750); err != nil {
		return nil, fmt.Errorf("ingest: create watcher rootDir: %w", err)
	}
	if logger == nil {
		logger = slog.Default()
	}

	return &Watcher{
		rootDir:  absRoot,
		enqueuer: enqueuer,
		logger:   logger,
		debounce: 500 * time.Millisecond,
	}, nil
}

// Run performs an initial scan and then watches rootDir until ctx is canceled.
func (w *Watcher) Run(ctx context.Context) error {
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("ingest: init fsnotify watcher: %w", err)
	}
	defer func() { _ = fsw.Close() }()

	if err := w.addTreeAndScan(ctx, fsw, w.rootDir); err != nil {
		return err
	}

	w.logger.Info("watching library directory for new books", slog.String("dir", w.rootDir))

	var (
		mu     sync.Mutex
		timers = make(map[string]*time.Timer)
	)
	defer func() {
		mu.Lock()
		for _, t := range timers {
			t.Stop()
		}
		mu.Unlock()
	}()

	schedule := func(filePath string) {
		mu.Lock()
		defer mu.Unlock()
		if existing, ok := timers[filePath]; ok {
			existing.Stop()
		}
		timers[filePath] = time.AfterFunc(w.debounce, func() {
			mu.Lock()
			delete(timers, filePath)
			mu.Unlock()
			if ctx.Err() == nil {
				w.enqueuePath(ctx, filePath)
			}
		})
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case err, ok := <-fsw.Errors:
			if !ok {
				return nil
			}
			w.logger.Warn("library watcher error", slog.Any("error", err))
		case ev, ok := <-fsw.Events:
			if !ok {
				return nil
			}
			if ev.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Rename) == 0 {
				continue
			}

			if info, err := os.Stat(ev.Name); err == nil && info.IsDir() {
				if !isHiddenPath(w.rootDir, ev.Name) {
					_ = w.addTreeAndScan(ctx, fsw, ev.Name)
				}
				continue
			}

			if w.shouldIngestPath(ev.Name) {
				schedule(ev.Name)
			}
		}
	}
}

func (w *Watcher) addTreeAndScan(ctx context.Context, fsw *fsnotify.Watcher, startDir string) error {
	return filepath.WalkDir(startDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			w.logger.Warn("skipping unreadable path during library scan", slog.String("path", p), slog.Any("error", walkErr))
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}

		if p != w.rootDir && isHiddenName(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		if d.IsDir() {
			if err := fsw.Add(p); err != nil {
				w.logger.Warn("failed to watch directory", slog.String("dir", p), slog.Any("error", err))
			}
			return nil
		}

		if w.shouldIngestPath(p) {
			w.enqueuePath(ctx, p)
		}
		return nil
	})
}

func (w *Watcher) enqueuePath(ctx context.Context, filePath string) {
	dedupeKey := "ingest:" + filePath
	if _, _, err := w.enqueuer.Enqueue(ctx, JobKindIngestFile, IngestFilePayload{Path: filePath}, dedupeKey); err != nil {
		w.logger.Warn("failed to enqueue ingest job", slog.String("path", filePath), slog.Any("error", err))
	}
}

func (w *Watcher) shouldIngestPath(fullPath string) bool {
	if isHiddenPath(w.rootDir, fullPath) {
		return false
	}
	rel, err := filepath.Rel(w.rootDir, fullPath)
	if err != nil || strings.HasPrefix(rel, "..") {
		return false
	}
	if isContentAddressedPath(filepath.ToSlash(rel)) {
		return false
	}
	_, _, err = detectFormat(fullPath)
	return err == nil
}

func isContentAddressedPath(slashRelPath string) bool {
	return contentAddressedPathRe.MatchString(strings.ToLower(slashRelPath))
}

func isHiddenName(name string) bool {
	return strings.HasPrefix(name, ".")
}

func isHiddenPath(root, fullPath string) bool {
	rel, err := filepath.Rel(root, fullPath)
	if err != nil {
		return true
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part != "" && part != "." && isHiddenName(part) {
			return true
		}
	}
	return false
}
