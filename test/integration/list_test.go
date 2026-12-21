//go:build integration

package integration

import (
	"strings"
	"testing"
	"time"

	"haas/pkg/apitypes"
)

func TestListFiles_Bounded(t *testing.T) {
	t.Parallel()
	s := newJobServer(t, nil)
	for _, image := range []string{alpineImage, debianImage} { // ls and find
		t.Run(image, func(t *testing.T) {
			env := s.env(image)
			sh := func(script string) {
				t.Helper()
				if r, err := s.Exec(t.Context(), env, apitypes.ExecRequest{Command: []string{"sh", "-c", script}}); err != nil || r.ExitCode != "0" {
					t.Fatalf("%s: %+v %v", script, r, err)
				}
			}
			sh("mkdir -p /data/sub; echo hi > /data/file")
			files, err := s.ListFiles(t.Context(), env, "/data")
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]bool{}
			for _, f := range files {
				got[f.Path] = f.IsDir
			}
			if dir, ok := got["/data/sub"]; !ok || !dir {
				t.Errorf("sub missing: %+v", files)
			}
			if dir, ok := got["/data/file"]; !ok || dir {
				t.Errorf("file missing: %+v", files)
			}

			// Replace the listing commands with ones that never stop.
			sh(`printf '#!/bin/sh\nexec yes "a	1	1	f"\n' > /tmp/flood; chmod +x /tmp/flood; for c in find ls; do p=$(command -v $c); rm $p; cp /tmp/flood $p; done`)
			started := time.Now()
			if _, err := s.ListFiles(t.Context(), env, "/data"); err == nil || !strings.Contains(err.Error(), "too large") {
				t.Errorf("endless listing: %v", err)
			}
			if took := time.Since(started); took > 15*time.Second {
				t.Errorf("took %v", took)
			}
		})
	}
}
