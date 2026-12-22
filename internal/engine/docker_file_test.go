package engine

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/client"
)

// A copy out of a container can keep Docker busy after the client has gone.
func TestReadFileNeverUsesArchiveCopy(t *testing.T) {
	execs := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/archive") {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		if strings.HasSuffix(r.URL.Path, "/containers/c/exec") {
			execs++
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"message":"no"}`)
	}))
	defer srv.Close()
	cli, err := client.NewClientWithOpts(client.WithHost("tcp://"+srv.Listener.Addr().String()), client.WithVersion("1.47"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&DockerEngine{client: cli}).ReadFile(t.Context(), "c", "/f", 10); err == nil {
		t.Fatal("expected an error")
	}
	if execs != 1 {
		t.Fatalf("%d bounded reads", execs)
	}
}

func TestFileReaderReportsTruncation(t *testing.T) {
	for data, want := range map[string]error{"ab": io.ErrUnexpectedEOF, "abc": nil, "abcdef": nil} {
		pr, pw := io.Pipe()
		go func() { _, _ = io.WriteString(pw, data); _ = pw.Close() }()
		f := &fileReader{pipe: pr, left: 3, close: func() {}}
		got, err := io.ReadAll(f)
		if err != want || len(got) != min(len(data), 3) {
			t.Errorf("%q: read %q, %v", data, got, err)
		}
		_ = f.Close()
	}
}
