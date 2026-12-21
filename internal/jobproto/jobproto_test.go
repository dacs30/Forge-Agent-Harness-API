package jobproto

import (
	"strings"
	"testing"

	"haas/internal/domain"
)

func TestStatusRoundTrip(t *testing.T) {
	code := 143
	in := Status{State: domain.JobCancelled, ExitCode: &code, Signal: 15, Reason: ReasonNotExecutable, StartedMS: 1 << 45, FinishedMS: 1 << 45, SegmentSize: MaxSegmentSize,
		Stdout: Log{First: 1 << 30, End: 1<<60 + 5, Dropped: 1 << 62}, Stderr: Log{End: 3}}
	b, err := in.Encode()
	if err != nil || len(b) != StatusSize {
		t.Fatalf("%d bytes, %v", len(b), err)
	}
	out, err := Decode(b)
	if err != nil || out.State != in.State || *out.ExitCode != code || out.Stdout != in.Stdout {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestDecodeRejectsHostileStatus(t *testing.T) {
	for name, s := range map[string]string{
		"empty":            ``,
		"torn":             `{"state":"exi`,
		"unknown state":    `{"state":"done","segment_size":65536}`,
		"claims lost":      `{"state":"lost","segment_size":65536}`,
		"no exit code":     `{"state":"exited","segment_size":65536}`,
		"exit code":        `{"state":"exited","exit_code":256,"segment_size":65536}`,
		"negative code":    `{"state":"exited","exit_code":-1,"segment_size":65536}`,
		"signal":           `{"state":"exited","exit_code":1,"signal":4000,"segment_size":65536}`,
		"zero segments":    `{"state":"running","segment_size":0}`,
		"tiny segments":    `{"state":"running","segment_size":1}`,
		"huge range":       `{"state":"running","segment_size":65536,"stdout":{"end":9000000000000000000}}`,
		"first beyond end": `{"state":"running","segment_size":65536,"stderr":{"first":9000000000000000000,"end":5}}`,
		"negative end":     `{"state":"running","segment_size":65536,"stdout":{"end":-1}}`,
		"overflow":         `{"state":"running","segment_size":65536,"stdout":{"end":99999999999999999999}}`,
		"oversized":        `{"state":"running","segment_size":65536}` + strings.Repeat(" ", StatusSize),
	} {
		if got, err := Decode([]byte(s)); err == nil {
			t.Errorf("%s: accepted %+v", name, got)
		}
	}
}
