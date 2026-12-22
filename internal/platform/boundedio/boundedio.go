// Package boundedio reads untrusted input without unbounded memory.
package boundedio

import (
	"errors"
	"io"
)

// ReadAll reads r to the end, or fails if it holds more than limit bytes.
func ReadAll(r io.Reader, limit int64) ([]byte, error) {
	if limit < 0 {
		return nil, errors.New("limit must be non-negative")
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("request body too large")
	}
	return data, nil
}
