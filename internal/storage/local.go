package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	extPattern    = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
)

// LocalStore implements Store on the local filesystem.
// Originals are stored immutably under libraryDir/{sha256[:2]}/{sha256}.{ext}.
// Derived files are stored under derivedDir/{key} and may be regenerated.
type LocalStore struct {
	libraryDir string
	derivedDir string
}

// NewLocalStore creates a LocalStore and ensures its root directories exist.
func NewLocalStore(libraryDir, derivedDir string) (*LocalStore, error) {
	if strings.TrimSpace(libraryDir) == "" || strings.TrimSpace(derivedDir) == "" {
		return nil, errors.New("storage: libraryDir and derivedDir are required")
	}

	absLib, err := filepath.Abs(libraryDir)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve libraryDir: %w", err)
	}
	absDerived, err := filepath.Abs(derivedDir)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve derivedDir: %w", err)
	}

	if err := ensureWritableDir(absLib); err != nil {
		return nil, fmt.Errorf("storage: libraryDir: %w", err)
	}
	if err := ensureWritableDir(absDerived); err != nil {
		return nil, fmt.Errorf("storage: derivedDir: %w", err)
	}

	return &LocalStore{
		libraryDir: absLib,
		derivedDir: absDerived,
	}, nil
}

func ensureWritableDir(dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".bookkeeper-write-check-*")
	if err != nil {
		return fmt.Errorf("directory %q is not writable: %w", dir, err)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

// PutOriginal stores an immutable content-addressed original file.
func (s *LocalStore) PutOriginal(ctx context.Context, sha256Hex, ext string, r io.Reader) (string, int64, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}

	sha256Hex = strings.ToLower(strings.TrimSpace(sha256Hex))
	if !sha256Pattern.MatchString(sha256Hex) {
		return "", 0, fmt.Errorf("%w: invalid sha256 %q", ErrInvalidKey, sha256Hex)
	}

	ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	if !extPattern.MatchString(ext) {
		return "", 0, fmt.Errorf("%w: invalid extension %q", ErrInvalidKey, ext)
	}

	key := path.Join(sha256Hex[:2], sha256Hex+"."+ext)
	destPath, err := safeJoin(s.libraryDir, key)
	if err != nil {
		return "", 0, err
	}

	// Originals are immutable: if already present, return existing info without mutating.
	if info, err := os.Stat(destPath); err == nil {
		return key, info.Size(), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", 0, fmt.Errorf("storage: stat original: %w", err)
	}

	size, err := writeAtomic(destPath, r, false)
	if err != nil {
		// Handle concurrent writer creating the same immutable file.
		if errors.Is(err, os.ErrExist) {
			info, statErr := os.Stat(destPath)
			if statErr == nil {
				return key, info.Size(), nil
			}
		}
		return "", 0, fmt.Errorf("storage: write original: %w", err)
	}

	return key, size, nil
}

// OpenOriginal opens an immutable original file by its relative storage key.
func (s *LocalStore) OpenOriginal(ctx context.Context, key string) (File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fullPath, err := safeJoin(s.libraryDir, key)
	if err != nil {
		return nil, err
	}
	return openFile(fullPath)
}

// DeleteOriginal removes an original file from libraryDir if it exists.
func (s *LocalStore) DeleteOriginal(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fullPath, err := safeJoin(s.libraryDir, key)
	if err != nil {
		return err
	}
	if err := os.Remove(fullPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("storage: delete original: %w", err)
	}
	return nil
}

// PutDerived writes or replaces a derived file (e.g. cover thumbnail).
func (s *LocalStore) PutDerived(ctx context.Context, key string, r io.Reader) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	destPath, err := safeJoin(s.derivedDir, key)
	if err != nil {
		return 0, err
	}
	size, err := writeAtomic(destPath, r, true)
	if err != nil {
		return 0, fmt.Errorf("storage: write derived: %w", err)
	}
	return size, nil
}

// OpenDerived opens a derived file by its relative key.
func (s *LocalStore) OpenDerived(ctx context.Context, key string) (File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fullPath, err := safeJoin(s.derivedDir, key)
	if err != nil {
		return nil, err
	}
	return openFile(fullPath)
}

// DeleteDerived removes a derived file if it exists.
func (s *LocalStore) DeleteDerived(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fullPath, err := safeJoin(s.derivedDir, key)
	if err != nil {
		return err
	}
	if err := os.Remove(fullPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("storage: delete derived: %w", err)
	}
	return nil
}

func openFile(fullPath string) (File, error) {
	f, err := os.Open(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("storage: open file: %w", err)
	}
	return f, nil
}

func safeJoin(root, key string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" || strings.HasPrefix(key, "/") || strings.Contains(key, "\\") {
		return "", fmt.Errorf("%w: %q", ErrInvalidKey, key)
	}

	cleaned := filepath.Clean(filepath.FromSlash(key))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q", ErrInvalidKey, key)
	}

	fullPath := filepath.Join(root, cleaned)
	rel, err := filepath.Rel(root, fullPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q", ErrInvalidKey, key)
	}
	return fullPath, nil
}

func writeAtomic(destPath string, r io.Reader, overwrite bool) (int64, error) {
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return 0, err
	}

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return 0, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	n, err := io.Copy(tmp, r)
	if err != nil {
		return 0, err
	}
	if err := tmp.Sync(); err != nil {
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}

	if !overwrite {
		// Link fails with os.ErrExist if destPath already exists, guaranteeing immutability.
		if err := os.Link(tmpPath, destPath); err != nil {
			return 0, err
		}
		_ = os.Remove(tmpPath)
		cleanup = false
		return n, nil
	}

	if err := os.Rename(tmpPath, destPath); err != nil {
		return 0, err
	}
	cleanup = false
	return n, nil
}
