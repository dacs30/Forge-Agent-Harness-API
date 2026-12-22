package main

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strconv"
	"syscall"

	"haas/internal/adapters/docker/jobproto"
)

// cat writes a header and then the contents of one regular file. The size is
// fixed when the file is opened, so a file that grows or is swapped meanwhile
// cannot make the read longer.
func cat(args []string, out io.Writer) int {
	if len(args) != 2 {
		return 2
	}
	limit, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil || limit < 0 {
		return 2
	}
	f, size, reason := openRegular(args[0], limit)
	header, err := jobproto.FileHeader{Size: size, Error: reason}.Encode()
	if err != nil {
		return 2
	}
	if code := write(out, header); code != 0 || reason != "" {
		return code
	}
	defer func() { _ = f.Close() }()
	if _, err := io.CopyN(out, f, size); err != nil {
		return 1
	}
	return 0
}

func openRegular(path string, limit int64) (*os.File, int64, string) {
	// O_NONBLOCK: opening a FIFO must not wait for a writer.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			return nil, 0, jobproto.FileNotFound
		case errors.Is(err, fs.ErrPermission):
			return nil, 0, jobproto.FileDenied
		case errors.Is(err, syscall.ENXIO): // a socket
			return nil, 0, jobproto.FileNotRegular
		}
		return nil, 0, jobproto.FileFailed
	}
	info, err := f.Stat()
	reason := ""
	switch {
	case err != nil:
		reason = jobproto.FileFailed
	case !info.Mode().IsRegular():
		reason = jobproto.FileNotRegular
	case info.Size() > limit:
		reason = jobproto.FileTooLarge
	}
	if reason != "" {
		_ = f.Close()
		return nil, 0, reason
	}
	return f, info.Size(), ""
}
