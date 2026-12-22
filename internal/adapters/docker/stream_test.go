package docker

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"testing"
)

func frame(stream byte, payload string) []byte {
	header := make([]byte, 8)
	header[0] = stream
	binary.BigEndian.PutUint32(header[4:], uint32(len(payload)))
	return append(header, payload...)
}

func TestDemux(t *testing.T) {
	input := slices.Concat(frame(1, "out"), frame(2, "err"), frame(1, "more"))
	collect := func(b []byte) (got []string, err error) {
		err = demux(bytes.NewReader(b), func(stream string, data []byte) error {
			got = append(got, stream+":"+string(data))
			return nil
		})
		return got, err
	}
	if got, err := collect(input); err != nil || !slices.Equal(got, []string{"stdout:out", "stderr:err", "stdout:more"}) {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, err := collect(input[:len(input)-1]); !errors.Is(err, io.ErrUnexpectedEOF) || len(got) != 2 {
		t.Fatalf("truncated stream: got %q, %v", got, err)
	}
	stop := errors.New("stop")
	if err := demux(bytes.NewReader(input), func(string, []byte) error { return stop }); err != stop {
		t.Fatalf("handler error: got %v", err)
	}
}
