package file

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"

	"haas/internal/environment"
	"haas/internal/platform/boundedio"
)

var (
	ErrPathRequired = errors.New("path query parameter is required")
	ErrInvalidPath  = errors.New("invalid path")
	ErrReadBody     = errors.New("failed to read request body")
	ErrList         = errors.New("failed to list files")
	ErrRead         = errors.New("failed to read file")
	ErrWrite        = errors.New("failed to write file")
)

type Service struct {
	envs               *environment.Service
	runtime            Runtime
	logger             *slog.Logger
	maxFileUploadBytes int64
	maxDownloadBytes   int64
}

func NewService(envs *environment.Service, runtime Runtime, logger *slog.Logger, maxFileUploadBytes, maxDownloadBytes int64) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		envs:               envs,
		runtime:            runtime,
		logger:             logger,
		maxFileUploadBytes: maxFileUploadBytes,
		maxDownloadBytes:   maxDownloadBytes,
	}
}

func (s *Service) List(ctx context.Context, envID, userID, rawPath string) ([]Info, error) {
	env, err := s.envs.Running(ctx, envID, userID)
	if err != nil {
		return nil, err
	}

	if rawPath == "" {
		rawPath = "/"
	}
	path, err := sanitizePath(rawPath)
	if err != nil {
		return nil, ErrInvalidPath
	}

	files, err := s.runtime.ListFiles(ctx, env.ContainerID, path)
	if err != nil {
		s.logger.Error("list files failed", "error", err, "env_id", env.ID, "path", path)
		return nil, fmt.Errorf("%w: %w", ErrList, err)
	}

	s.envs.Touch(ctx, env)
	return files, nil
}

func (s *Service) Read(ctx context.Context, envID, userID, rawPath string) (string, io.ReadCloser, error) {
	env, err := s.envs.Running(ctx, envID, userID)
	if err != nil {
		return "", nil, err
	}

	if rawPath == "" {
		return "", nil, ErrPathRequired
	}
	path, err := sanitizePath(rawPath)
	if err != nil {
		return "", nil, ErrInvalidPath
	}

	reader, err := s.runtime.ReadFile(ctx, env.ContainerID, path, s.maxDownloadBytes)
	if err != nil {
		s.logger.Error("read file failed", "error", err, "env_id", env.ID, "path", path)
		return "", nil, fmt.Errorf("%w: %w", ErrRead, err)
	}

	s.envs.Touch(ctx, env)
	return path, reader, nil
}

func (s *Service) Write(ctx context.Context, envID, userID, rawPath string, content io.Reader) error {
	env, err := s.envs.Running(ctx, envID, userID)
	if err != nil {
		return err
	}

	if rawPath == "" {
		return ErrPathRequired
	}
	path, err := sanitizePath(rawPath)
	if err != nil {
		return ErrInvalidPath
	}

	data, err := boundedio.ReadAll(content, s.maxFileUploadBytes)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrReadBody, err)
	}

	if err := s.runtime.WriteFile(ctx, env.ContainerID, path, bytes.NewReader(data)); err != nil {
		s.logger.Error("write file failed", "error", err, "env_id", env.ID, "path", path)
		return fmt.Errorf("%w: %v", ErrWrite, err)
	}

	s.envs.Touch(ctx, env)
	return nil
}

// sanitizePath resolves traversal sequences by forcing the path to be rooted at
// "/" before cleaning, so "../../etc/passwd" becomes "/etc/passwd" and can
// never escape the container's filesystem root.
func sanitizePath(raw string) (string, error) {
	if strings.ContainsAny(raw, "\x00\r\n") {
		return "", fmt.Errorf("path contains invalid characters")
	}
	return filepath.Clean("/" + raw), nil
}
