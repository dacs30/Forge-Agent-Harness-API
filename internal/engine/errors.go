package engine

import "errors"

// Errors that callers can act on. Any other error is a runtime failure.
var (
	ErrFileNotFound    = errors.New("file not found")
	ErrFileNotRegular  = errors.New("path is not a regular file")
	ErrFileTooLarge    = errors.New("file is larger than the read limit")
	ErrFileDenied      = errors.New("permission denied")
	ErrListingTooLarge = errors.New("directory listing is too large")

	// ErrHelperUnavailable means that this server cannot read files or run jobs.
	ErrHelperUnavailable = errors.New("no container helper for this platform; build the server with make build and use a linux/amd64 or linux/arm64 Docker daemon")
)
