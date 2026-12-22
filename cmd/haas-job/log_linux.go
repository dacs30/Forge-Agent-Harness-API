package main

import (
	"os"
	"sync"

	"haas/internal/adapters/docker/jobproto"
)

// segmentLog keeps the most recent output of one stream in a bounded set of
// files. Write always consumes its input, so the workload never blocks on it.
type segmentLog struct {
	jobID, stream string
	size          int64
	publish       func() // makes state() visible to the server

	mu    sync.Mutex
	pos   jobproto.Log
	file  *os.File
	index int64
}

func (l *segmentLog) state() jobproto.Log {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pos
}

func (l *segmentLog) Write(p []byte) {
	for len(p) > 0 {
		if index := l.pos.End / l.size; l.file == nil || index != l.index {
			if !l.open(index) {
				l.drop(len(p))
				return
			}
		}
		chunk := p[:min(int64(len(p)), l.size-l.pos.End%l.size)]
		n, err := l.file.WriteAt(chunk, l.pos.End%l.size)
		l.mu.Lock()
		l.pos.End += int64(n)
		l.mu.Unlock()
		p = p[n:]
		if err != nil {
			l.drop(len(p))
			return
		}
	}
}

func (l *segmentLog) drop(n int) {
	l.mu.Lock()
	l.pos.Dropped += int64(n)
	l.mu.Unlock()
}

// open moves to a segment. Readers learn the new range before old data goes.
func (l *segmentLog) open(index int64) bool {
	f, err := os.OpenFile(jobproto.SegmentPath(l.jobID, l.stream, index), os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return false
	}
	if l.file != nil {
		_ = l.file.Close()
	}
	l.file, l.index = f, index
	if old := index - jobproto.Segments; old >= 0 {
		l.mu.Lock()
		l.pos.First = old + 1
		l.mu.Unlock()
		l.publish()
		_ = os.Remove(jobproto.SegmentPath(l.jobID, l.stream, old))
	}
	return true
}
