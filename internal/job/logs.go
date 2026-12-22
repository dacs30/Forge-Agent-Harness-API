package job

import (
	"encoding/base64"
	"unicode/utf8"
)

// page encodes a chunk without splitting a character that is still arriving.
func page(chunk LogChunk, stream string, offset int64, final bool) *Logs {
	data := chunk.Data
	atEnd := final && (len(data) == 0 || chunk.Offset+int64(len(data)) >= chunk.End)
	if !atEnd {
		data = data[:len(data)-incompleteRune(data)]
	}
	logs := &Logs{
		Stream:       stream,
		Encoding:     "utf-8",
		Data:         string(data),
		Offset:       chunk.Offset,
		NextOffset:   chunk.Offset + int64(len(data)),
		SkippedBytes: max(chunk.Offset-offset, 0),
		DroppedBytes: chunk.Dropped,
		EOF:          atEnd,
	}
	if !utf8.Valid(data) {
		logs.Encoding, logs.Data = "base64", base64.StdEncoding.EncodeToString(data)
	}
	return logs
}

// incompleteRune returns the length of a truncated UTF-8 sequence at the end of b.
func incompleteRune(b []byte) int {
	for n := 1; n < utf8.UTFMax && n <= len(b); n++ {
		if tail := b[len(b)-n:]; utf8.RuneStart(tail[0]) {
			if utf8.FullRune(tail) {
				return 0
			}
			return n
		}
	}
	return 0
}
