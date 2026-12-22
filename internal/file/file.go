// Package file lists, reads and writes files inside environments.
package file

import (
	"context"
	"errors"
	"io"
)

type Info struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	IsDir   bool   `json:"is_dir"`
	ModTime string `json:"mod_time"`
}

// Runtime accesses files in a container. The workload controls these files, so
// implementations bound the time and memory they use.
type Runtime interface {
	ListFiles(ctx context.Context, containerID, path string) ([]Info, error)
	// ReadFile returns the contents of a regular file of at most maxBytes.
	ReadFile(ctx context.Context, containerID, path string, maxBytes int64) (io.ReadCloser, error)
	WriteFile(ctx context.Context, containerID, path string, content io.Reader) error
}

// Runtime errors that callers can act on.
var (
	ErrNotFound        = errors.New("file not found")
	ErrNotRegular      = errors.New("path is not a regular file")
	ErrTooLarge        = errors.New("file is larger than the read limit")
	ErrDenied          = errors.New("permission denied")
	ErrListingTooLarge = errors.New("directory listing is too large")
)
