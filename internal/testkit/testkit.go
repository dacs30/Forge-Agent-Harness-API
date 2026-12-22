// Package testkit holds helpers shared by the tests of several packages.
package testkit

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"log/slog"
	"testing"
	"time"

	"haas/internal/environment"
)

func Logger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// RunningEnvironment stores a running environment with an hour to live.
func RunningEnvironment(t *testing.T, repo environment.Repository, id, tenantID, userID string) {
	t.Helper()
	now := time.Now()
	if err := repo.Create(t.Context(), &environment.Environment{
		ID:          id,
		TenantID:    tenantID,
		UserID:      userID,
		Status:      environment.StatusRunning,
		ContainerID: "container_" + id,
		CreatedAt:   now,
		LastUsedAt:  now,
		ExpiresAt:   now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("store environment: %v", err)
	}
}

// SkillArchive builds a gzip-compressed tar archive from the given files,
// keyed by their path relative to the skill root.
func SkillArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		hdr := &tar.Header{Name: name, Mode: 0644, Size: int64(len(content))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header: %v", err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatalf("write tar body: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}
