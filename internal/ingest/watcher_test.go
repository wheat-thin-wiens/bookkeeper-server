package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/storage"
)

type recordingEnqueuer struct {
	mu    sync.Mutex
	paths []string
	ch    chan string
}

func newRecordingEnqueuer() *recordingEnqueuer {
	return &recordingEnqueuer{
		ch: make(chan string, 16),
	}
}

func (r *recordingEnqueuer) Enqueue(_ context.Context, _ string, payload any, _ string) (uuid.UUID, bool, error) {
	p, ok := payload.(IngestFilePayload)
	if ok {
		r.mu.Lock()
		r.paths = append(r.paths, p.Path)
		r.mu.Unlock()
		select {
		case r.ch <- p.Path:
		default:
		}
	}
	return uuid.New(), true, nil
}

func TestIsContentAddressedPath(t *testing.T) {
	validHash := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	if !isContentAddressedPath("01/" + validHash + ".pdf") {
		t.Errorf("expected content-addressed pdf path to be recognized")
	}
	if !isContentAddressedPath("ab/" + validHash + ".epub") {
		t.Errorf("expected content-addressed epub path to be recognized")
	}
	if isContentAddressedPath("books/sicp.pdf") {
		t.Errorf("regular subdir pdf should not be treated as content-addressed")
	}
	if isContentAddressedPath("sicp.pdf") {
		t.Errorf("root pdf should not be treated as content-addressed")
	}
}

func TestWatcherEnqueuesDroppedPDFAndIgnoresOriginals(t *testing.T) {
	dir := t.TempDir()

	// Pre-populate a content-addressed original that MUST be ignored on scan.
	validHash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shardDir := filepath.Join(dir, "aa")
	if err := os.MkdirAll(shardDir, 0o750); err != nil {
		t.Fatalf("mkdir shard: %v", err)
	}
	if err := os.WriteFile(filepath.Join(shardDir, validHash+".pdf"), []byte("%PDF-1.4"), 0o640); err != nil {
		t.Fatalf("write shard file: %v", err)
	}

	enq := newRecordingEnqueuer()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	w, err := NewWatcher(dir, enq, logger)
	if err != nil {
		t.Fatalf("NewWatcher(): %v", err)
	}
	w.debounce = 50 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- w.Run(ctx)
	}()

	// Wait briefly for initial scan to settle, then drop a real PDF.
	time.Sleep(100 * time.Millisecond)

	droppedPath := filepath.Join(dir, "dropped_book.pdf")
	if err := os.WriteFile(droppedPath, []byte("%PDF-1.4\n%%EOF\n"), 0o640); err != nil {
		t.Fatalf("write dropped pdf: %v", err)
	}

	select {
	case got := <-enq.ch:
		if got != droppedPath {
			t.Errorf("enqueued path = %q, want %q", got, droppedPath)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for watcher to enqueue dropped_book.pdf")
	}

	cancel()
	if err := <-done; err != nil {
		t.Errorf("Watcher.Run() returned error: %v", err)
	}
}

func TestIngestFileHandlerConsumesDroppedFile(t *testing.T) {
	dir := t.TempDir()
	libDir := filepath.Join(dir, "library")
	store, err := storage.NewLocalStore(libDir, filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore(): %v", err)
	}

	cat := newMemCatalog()
	svc := NewService(store, cat)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := NewIngestFileHandler(svc, logger)

	droppedPath := filepath.Join(libDir, "My Clean Book.pdf")
	if err := os.WriteFile(droppedPath, buildValidTestPDF(t), 0o640); err != nil {
		t.Fatalf("write dropped pdf: %v", err)
	}

	raw, _ := json.Marshal(IngestFilePayload{Path: droppedPath})
	if err := handler(context.Background(), raw); err != nil {
		t.Fatalf("handler() error = %v", err)
	}

	// Dropped file should be removed, leaving only the single content-addressed original.
	if _, err := os.Stat(droppedPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected dropped file to be removed after ingest, stat err = %v", err)
	}
	if cat.created != 1 {
		t.Errorf("catalog created = %d, want 1", cat.created)
	}
}

func TestIngestFileHandlerWarnsAndIngestsOnMetadataDuplicate(t *testing.T) {
	dir := t.TempDir()
	libDir := filepath.Join(dir, "library")
	store, err := storage.NewLocalStore(libDir, filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore(): %v", err)
	}

	cat := newMemCatalog()
	// Seed an existing book with the same title/author as buildValidTestPDF, different bytes/SHA-256.
	existing, _, err := cat.CreateBookFromIngest(context.Background(), catalog.IngestBookInput{
		Title:            "Designing Data-Intensive Applications",
		Authors:          []string{"Martin Kleppmann"},
		SHA256:           "5555555555555555555555555555555555555555555555555555555555555555",
		Format:           "pdf",
		MimeType:         "application/pdf",
		SizeBytes:        100,
		OriginalFilename: "existing-ddia.pdf",
		StorageKey:       "55/5555555555555555555555555555555555555555555555555555555555555555.pdf",
	})
	if err != nil {
		t.Fatalf("seed book: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	svc := NewService(store, cat).WithMetadataSearcher(nil, logger)
	handler := NewIngestFileHandler(svc, logger)

	droppedPath := filepath.Join(libDir, "ddia-copy.pdf")
	if err := os.WriteFile(droppedPath, buildValidTestPDF(t), 0o640); err != nil {
		t.Fatalf("write dropped pdf: %v", err)
	}

	raw, _ := json.Marshal(IngestFilePayload{Path: droppedPath})
	if err := handler(context.Background(), raw); err != nil {
		t.Fatalf("handler() error = %v", err)
	}

	if _, err := os.Stat(droppedPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected dropped file to be removed after ingest, stat err = %v", err)
	}
	if cat.created != 2 {
		t.Errorf("catalog created = %d, want 2 (watcher bypasses interactive prompt)", cat.created)
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "potential metadata duplicate") || !strings.Contains(logged, existing.ID.String()) {
		t.Errorf("expected warning log referencing existing book %s, got %q", existing.ID, logged)
	}
}
