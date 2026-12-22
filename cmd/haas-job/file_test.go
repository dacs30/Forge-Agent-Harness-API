package main

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"haas/internal/adapters/docker/jobproto"
)

func TestCat(t *testing.T) {
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	if err := os.WriteFile(path("file"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path("empty"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("file", path("link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path("fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, limit, data, reason string }{
		{"file", "5", "hello", ""},
		{"file", "4", "", jobproto.FileTooLarge},
		{"empty", "0", "", ""},
		{"link", "5", "hello", ""},
		{"fifo", "5", "", jobproto.FileNotRegular},
		{".", "5", "", jobproto.FileNotRegular},
		{"missing", "5", "", jobproto.FileNotFound},
		{"file/child", "5", "", jobproto.FileNotFound},
	} {
		var out bytes.Buffer
		if code := cat([]string{path(tc.name), tc.limit}, &out); code != 0 {
			t.Errorf("%s: exit code %d", tc.name, code)
			continue
		}
		h, err := jobproto.DecodeFileHeader(out.Next(jobproto.FileHeaderSize), 5)
		if err != nil || h.Error != tc.reason || h.Size != int64(len(tc.data)) || out.String() != tc.data {
			t.Errorf("%s limit %s: %+v %v %q", tc.name, tc.limit, h, err, out.String())
		}
	}
}
