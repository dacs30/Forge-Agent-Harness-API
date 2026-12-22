//go:build integration

package integration

import (
	"bytes"
	"crypto/rand"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"haas/internal/platform/config"
	"haas/pkg/apitypes"
)

func TestReadFile_Bounded(t *testing.T) {
	t.Parallel()
	s := newJobServer(t, func(cfg *config.Config) { cfg.MaxFileDownloadMB = 8 })
	env := s.env(alpineImage)
	sh := func(script string) {
		t.Helper()
		if r, err := s.Exec(t.Context(), env, apitypes.ExecRequest{Command: []string{"sh", "-c", script}}); err != nil || r.ExitCode != "0" {
			t.Fatalf("%s: %+v %v", script, r, err)
		}
	}
	read := func(path string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.http.URL+"/v1/environments/"+env+"/files/content?path="+url.QueryEscape(path), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+integrationAPIKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, body
	}

	content := make([]byte, 5<<20+7)
	_, _ = rand.Read(content)
	if err := s.WriteFile(t.Context(), env, "/tmp/a b;$(x).bin", string(content)); err != nil {
		t.Fatal(err)
	}
	// The first read also installs the reader; the next one uses it.
	for range 2 {
		if code, body := read("/tmp/a b;$(x).bin"); code != http.StatusOK || !bytes.Equal(body, content) {
			t.Fatalf("status %d, %d bytes, content mismatch", code, len(body))
		}
	}

	sh(`cd /tmp; truncate -s 48M sparse; mkfifo fifo; ln -s sparse to-sparse; ln -s /dev/zero zero; echo ok > small; ln -s small link; : > empty`)
	started := time.Now()
	for path, want := range map[string]int{
		"/tmp/sparse":    http.StatusRequestEntityTooLarge,
		"/tmp/to-sparse": http.StatusRequestEntityTooLarge,
		"/tmp/fifo":      http.StatusBadRequest,
		"/tmp/zero":      http.StatusBadRequest,
		"/tmp":           http.StatusBadRequest,
		"/tmp/missing":   http.StatusNotFound,
		"/tmp/empty":     http.StatusOK,
		"/tmp/link":      http.StatusOK,
	} {
		if code, body := read(path); code != want {
			t.Errorf("%s: status %d, want %d: %.100s", path, code, want, body)
		}
	}
	if took := time.Since(started); took > 15*time.Second {
		t.Errorf("rejections took %v", took)
	}

	// A damaged reader is replaced.
	sh("echo broken > /.haas/supervisor")
	if code, body := read("/tmp/link"); code != http.StatusOK || string(body) != "ok\n" {
		t.Errorf("damaged reader: %d %q", code, body)
	}
}
