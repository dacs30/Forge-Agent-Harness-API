package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"haas/internal/adapters/docker/jobproto"
	"haas/internal/domain"
)

func TestReadRegularIsBounded(t *testing.T) {
	path := func(name string) string { return filepath.Join(t.TempDir(), name) }
	sparse := path("sparse")
	if err := os.WriteFile(sparse, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(sparse, 32<<20); err != nil {
		t.Fatal(err)
	}
	if b, err := readRegular(sparse, 1, 100); err != nil || len(b) != 100 || string(b[:3]) != "ata" {
		t.Fatalf("%d bytes, %v", len(b), err)
	}
	link, fifo := path("link"), path("fifo")
	if err := os.Symlink(sparse, link); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{link, fifo, t.TempDir(), "/dev/zero"} {
		if b, err := readRegular(p, 0, 10); err == nil {
			t.Errorf("%s: read %d bytes", p, len(b))
		}
	}
}

func TestReadJobLog(t *testing.T) {
	const size = jobproto.MinSegmentSize
	at := func(i int64) byte { return byte('a' + i%23) }
	type file struct{ from, to int64 }
	setup := func(first, end int64) (*jobproto.Status, map[int64]file) {
		files := map[int64]file{}
		for n := first; n <= end/size; n++ {
			files[n] = file{n * size, min((n+1)*size, end)}
		}
		return &jobproto.Status{SegmentSize: size, Stderr: jobproto.Log{First: first, End: end, Dropped: 4}}, files
	}
	read := func(files map[int64]file, before func()) func(int64, int64, int) ([]byte, bool, error) {
		return func(segment, skip int64, n int) ([]byte, bool, error) {
			before()
			f, ok := files[segment]
			if !ok {
				return nil, false, nil
			}
			var b []byte
			for i := f.from + skip; i < f.to && len(b) < n; i++ {
				b = append(b, at(i))
			}
			return b, true, nil
		}
	}
	check := func(t *testing.T, c domain.JobLogChunk, offset int64, n int) {
		t.Helper()
		if c.Offset != offset || len(c.Data) != n || c.Dropped != 4 {
			t.Fatalf("want %d bytes at %d, got %d at %d", n, offset, len(c.Data), c.Offset)
		}
		for i, b := range c.Data {
			if b != at(offset+int64(i)) {
				t.Fatalf("wrong byte at %d", offset+int64(i))
			}
		}
	}
	status, files := setup(5, 7*size+100)
	get := func(offset int64, limit int) domain.JobLogChunk {
		t.Helper()
		c, err := readLog(func() (*jobproto.Status, error) { return status, nil }, read(files, func() {}), "stderr", offset, limit)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	check(t, get(0, 10), 5*size, 10)                  // starts at the oldest retained byte
	check(t, get(6*size-5, 10), 6*size-5, 10)         // spans segments
	check(t, get(7*size+90, 1000), 7*size+90, 10)     // stops at the live end
	check(t, get(7*size+100, 1000), 7*size+100, 0)    // nothing new yet
	check(t, get(99*size, 1000), 99*size, 0)          // beyond the end
	check(t, get(5*size, 9*size), 5*size, 2*size+100) // everything

	delete(files, 6) // deleted by the workload: skip it instead of stalling
	check(t, get(6*size, 10), 7*size, 10)
	status, files = setup(0, 2*size) // ends exactly at a boundary
	delete(files, 2)
	check(t, get(2*size-3, 10), 2*size-3, 3)

	// Rotation between reading the status and the segment.
	status, files = setup(5, 7*size)
	current, rotated := status, false
	c, err := readLog(func() (*jobproto.Status, error) { return current, nil }, func(s, skip int64, n int) ([]byte, bool, error) {
		return read(files, func() {
			if !rotated {
				rotated = true
				current, files = setup(6, 8*size+1)
			}
		})(s, skip, n)
	}, "stderr", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if c.Offset == 5*size { // served from the old listing: also fine, if correct
		check(t, c, 5*size, 10)
	} else {
		check(t, c, 6*size, 10)
	}
}
