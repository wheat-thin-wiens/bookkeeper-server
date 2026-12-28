package storage

import (
	"context"
	"errors"
	"io"
	"io/fs"
)

var (
	// ErrNotFound is returned when a requested file does not exist in storage.
	ErrNotFound = errors.New("storage: file not found")
	// ErrInvalidKey is returned when a storage key or hash is malformed or unsafe.
	ErrInvalidKey = errors.New("storage: invalid key")
)

// File represents a readable, seekable stored file suitable for HTTP Range streaming.
type File interface {
	io.ReadSeekCloser
	Stat() (fs.FileInfo, error)
}

// Store abstracts persistence for immutable original book files and regenerable derived files.
type Store interface {
	// PutOriginal writes an immutable original book file at {sha256[:2]}/{sha256}.{ext}.
	// If the file already exists, it is never overwritten and the existing key and size are returned.
	PutOriginal(ctx context.Context, sha256Hex, ext string, r io.Reader) (key string, size int64, err error)

	// OpenOriginal opens an immutable original book file by its storage key.
	OpenOriginal(ctx context.Context, key string) (File, error)

	// DeleteOriginal removes an original book file if it exists (e.g., after replacing with a stripped copy).
	DeleteOriginal(ctx context.Context, key string) error

	// PutDerived writes or replaces a regenerable derived file (e.g., extracted cover).
	PutDerived(ctx context.Context, key string, r io.Reader) (size int64, err error)

	// OpenDerived opens a derived file by its key.
	OpenDerived(ctx context.Context, key string) (File, error)

	// DeleteDerived removes a derived file if it exists.
	DeleteDerived(ctx context.Context, key string) error
}
