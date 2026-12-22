package engine

import (
	"encoding/binary"
	"io"
)

// DemuxDockerStream reads Docker's multiplexed stream format and calls the
// handler for each chunk. The Docker stream header is 8 bytes:
// [stream_type(1)][0(3)][size(4 big-endian)]
func DemuxDockerStream(reader io.Reader, handler func(stream string, data []byte) error) error {
	header := make([]byte, 8)
	for {
		_, err := io.ReadFull(reader, header)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}

		streamType := "stdout"
		if header[0] == 2 {
			streamType = "stderr"
		}

		size := binary.BigEndian.Uint32(header[4:8])
		payload := make([]byte, size)
		if _, err := io.ReadFull(reader, payload); err != nil {
			return err
		}

		if err := handler(streamType, payload); err != nil {
			return err
		}
	}
}
