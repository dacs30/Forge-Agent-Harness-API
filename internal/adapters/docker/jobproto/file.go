package jobproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// FileHeaderSize is the fixed size of the JSON that precedes file contents.
const FileHeaderSize = 128

// Errors in a FileHeader.
const (
	FileNotFound   = "not_found"
	FileNotRegular = "not_regular"
	FileTooLarge   = "too_large"
	FileDenied     = "denied"
	FileFailed     = "failed"
)

// FileHeader starts the output of the supervisor's cat subcommand. Unless Error
// is set, exactly Size bytes follow.
type FileHeader struct {
	Size  int64  `json:"size"`
	Error string `json:"error,omitempty"`
}

func (h FileHeader) Encode() ([]byte, error) {
	b, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	return append(b, bytes.Repeat([]byte{' '}, FileHeaderSize-len(b))...), nil
}

// DecodeFileHeader parses an untrusted header for a read of at most limit bytes.
func DecodeFileHeader(b []byte, limit int64) (FileHeader, error) {
	var h FileHeader
	if err := json.Unmarshal(b, &h); err != nil {
		return h, fmt.Errorf("decode file header: %w", err)
	}
	if h.Size < 0 || h.Size > limit {
		return h, errors.New("invalid file size")
	}
	return h, nil
}
