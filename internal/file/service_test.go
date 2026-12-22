package file_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"haas/internal/adapters/storage/memory"
	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/file"
	"haas/internal/testkit"
)

func newService(repo environment.Repository, runtime file.Runtime, maxUpload, maxDownload int64) *file.Service {
	return file.NewService(environment.NewService(repo, testkit.Logger()), runtime, testkit.Logger(), maxUpload, maxDownload)
}

func TestFileService_ListFiles_SanitizesPathBeforeEngineCall(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)
	testkit.RunningEnvironment(t, mem, "env_test", "tenant", "user")

	var gotPath string
	svc := newService(mem, &engine.MockEngine{
		ListFilesFn: func(_ context.Context, _ string, path string) ([]file.Info, error) {
			gotPath = path
			return []file.Info{{Name: "passwd", Path: path}}, nil
		},
	}, 1024, 1024)

	if _, err := svc.List(ctx, "env_test", "user", "../../etc"); err != nil {
		t.Fatalf("list files: %v", err)
	}
	if gotPath != "/etc" {
		t.Fatalf("sanitized path: want /etc, got %q", gotPath)
	}
}

func TestFileService_ReadFile_ReturnsSanitizedPathAndOpenReader(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)
	testkit.RunningEnvironment(t, mem, "env_test", "tenant", "user")

	svc := newService(mem, &engine.MockEngine{
		ReadFileFn: func(_ context.Context, _ string, path string) (io.ReadCloser, error) {
			if path != "/tmp/example.txt" {
				t.Fatalf("engine path: want /tmp/example.txt, got %q", path)
			}
			return io.NopCloser(strings.NewReader("hello")), nil
		},
	}, 1024, 1024)

	path, reader, err := svc.Read(ctx, "env_test", "user", "tmp/example.txt")
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	defer reader.Close()
	if path != "/tmp/example.txt" {
		t.Fatalf("returned path: want /tmp/example.txt, got %q", path)
	}
}

func TestFileService_WriteFile_ValidatesPathBeforeReadingBody(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)
	testkit.RunningEnvironment(t, mem, "env_test", "tenant", "user")

	svc := newService(mem, &engine.MockEngine{}, 1024, 1024)
	err := svc.Write(ctx, "env_test", "user", "bad\npath", errReader{})
	if !errors.Is(err, file.ErrInvalidPath) {
		t.Fatalf("expected file.ErrInvalidPath before body read, got %v", err)
	}
}

func TestFileService_WriteFile_BodyLimit(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)
	testkit.RunningEnvironment(t, mem, "env_test", "tenant", "user")

	svc := newService(mem, &engine.MockEngine{}, 3, 1024)
	err := svc.Write(ctx, "env_test", "user", "/tmp/file.txt", strings.NewReader("toolong"))
	if !errors.Is(err, file.ErrReadBody) {
		t.Fatalf("expected file.ErrReadBody, got %v", err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) {
	return 0, errors.New("body should not be read")
}

// A destroy can fail and schedule a cleanup retry while a file operation is in
// flight. Recording the use must not undo that.
func TestFileService_DoesNotReviveStoppingEnvironment(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)
	testkit.RunningEnvironment(t, mem, "env_test", "tenant", "user")
	expiry := time.Now()
	stop := func() {
		env, err := mem.Get(ctx, "env_test", "user")
		if err != nil {
			t.Fatal(err)
		}
		env.Status, env.ExpiresAt = environment.StatusStopping, expiry
		if err := mem.Update(ctx, env); err != nil {
			t.Fatal(err)
		}
	}

	svc := newService(mem, &engine.MockEngine{
		ListFilesFn: func(context.Context, string, string) ([]file.Info, error) {
			stop()
			return nil, nil
		},
	}, 1024, 1024)
	if _, err := svc.List(ctx, "env_test", "user", "/"); err != nil {
		t.Fatal(err)
	}

	env, err := mem.Get(ctx, "env_test", "user")
	if err != nil {
		t.Fatal(err)
	}
	if env.Status != environment.StatusStopping || !env.ExpiresAt.Equal(expiry) {
		t.Fatalf("file operation revived the environment: status %q, expires %v", env.Status, env.ExpiresAt)
	}
}
