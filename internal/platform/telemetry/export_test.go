package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestExport(t *testing.T) {
	var paths sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths.Store(r.URL.Path, true)
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(200)
	}))
	defer srv.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL)
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	obs, shutdown, err := Configure(t.Context(), func(context.Context) (int64, error) { return 1, nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx, span := Start(obs.Context(t.Context()), "service.exec")
	Execution(ctx, 0, true, false)
	span.End()
	if err := shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/metrics", "/v1/traces"} {
		if _, ok := paths.Load(path); !ok {
			t.Errorf("no export to %s", path)
		}
	}
}
