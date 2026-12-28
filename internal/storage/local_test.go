package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalStorePutAndOpenOriginal(t *testing.T) {
	dir := t.TempDir()
	store, err := NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore() error = %v", err)
	}

	content := []byte("immutable epub bytes")
	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])

	key, size, err := store.PutOriginal(context.Background(), hash, ".EPUB", bytes.NewReader(content))
	if err != nil {
		t.Fatalf("PutOriginal() error = %v", err)
	}

	wantKey := hash[:2] + "/" + hash + ".epub"
	if key != wantKey {
		t.Errorf("key = %q, want %q", key, wantKey)
	}
	if size != int64(len(content)) {
		t.Errorf("size = %d, want %d", size, len(content))
	}

	// Re-putting with different content under the same hash must NOT overwrite the immutable original.
	key2, size2, err := store.PutOriginal(context.Background(), hash, "epub", bytes.NewReader([]byte("mutated")))
	if err != nil {
		t.Fatalf("second PutOriginal() error = %v", err)
	}
	if key2 != wantKey || size2 != int64(len(content)) {
		t.Fatalf("second PutOriginal() = (%q, %d), want (%q, %d)", key2, size2, wantKey, len(content))
	}

	f, err := store.OpenOriginal(context.Background(), key)
	if err != nil {
		t.Fatalf("OpenOriginal() error = %v", err)
	}
	defer func() { _ = f.Close() }()

	got, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("ReadAll() error = %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Errorf("content = %q, want %q", got, content)
	}

	if err := store.DeleteOriginal(context.Background(), key); err != nil {
		t.Fatalf("DeleteOriginal() error = %v", err)
	}
	if _, err := store.OpenOriginal(context.Background(), key); !errors.Is(err, ErrNotFound) {
		t.Errorf("OpenOriginal after delete error = %v, want ErrNotFound", err)
	}
	// Deleting an already-missing original is a no-op.
	if err := store.DeleteOriginal(context.Background(), key); err != nil {
		t.Errorf("second DeleteOriginal() error = %v, want nil", err)
	}
}

func TestLocalStoreDerived(t *testing.T) {
	dir := t.TempDir()
	store, err := NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore() error = %v", err)
	}

	ctx := context.Background()
	if _, err := store.PutDerived(ctx, "covers/abc.jpg", bytes.NewReader([]byte("v1"))); err != nil {
		t.Fatalf("PutDerived(v1) error = %v", err)
	}
	if _, err := store.PutDerived(ctx, "covers/abc.jpg", bytes.NewReader([]byte("v2-updated"))); err != nil {
		t.Fatalf("PutDerived(v2) error = %v", err)
	}

	f, err := store.OpenDerived(ctx, "covers/abc.jpg")
	if err != nil {
		t.Fatalf("OpenDerived() error = %v", err)
	}
	got, _ := io.ReadAll(f)
	_ = f.Close()
	if string(got) != "v2-updated" {
		t.Errorf("derived content = %q, want %q", got, "v2-updated")
	}

	if err := store.DeleteDerived(ctx, "covers/abc.jpg"); err != nil {
		t.Fatalf("DeleteDerived() error = %v", err)
	}
	if _, err := store.OpenDerived(ctx, "covers/abc.jpg"); !errors.Is(err, ErrNotFound) {
		t.Errorf("OpenDerived after delete error = %v, want ErrNotFound", err)
	}
}

func TestLocalStoreRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	store, err := NewLocalStore(filepath.Join(dir, "library"), filepath.Join(dir, "derived"))
	if err != nil {
		t.Fatalf("NewLocalStore() error = %v", err)
	}

	badKeys := []string{"", "../etc/passwd", "/etc/passwd", "a/../../secret"}
	for _, k := range badKeys {
		if _, err := store.OpenOriginal(context.Background(), k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("OpenOriginal(%q) error = %v, want ErrInvalidKey", k, err)
		}
		if _, err := store.OpenDerived(context.Background(), k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("OpenDerived(%q) error = %v, want ErrInvalidKey", k, err)
		}
	}
}

func TestNewLocalStoreRejectsReadOnlyDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("skipping permission test when running as root")
	}

	dir := t.TempDir()
	libDir := filepath.Join(dir, "library")
	derivedDir := filepath.Join(dir, "derived")
	if err := os.MkdirAll(libDir, 0o555); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(libDir, 0o750) })

	if _, err := NewLocalStore(libDir, derivedDir); err == nil {
		t.Fatal("NewLocalStore() expected error for read-only libraryDir, got nil")
	}
}
