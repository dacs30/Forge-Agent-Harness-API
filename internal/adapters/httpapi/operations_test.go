package httpapi_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"haas/internal/app"
	"haas/internal/domain"
	"haas/internal/engine"
	"haas/internal/platform/telemetry"
)

func TestOperationalTelemetry(t *testing.T) {
	s, e, l, cfg, mgr := testDeps()
	reader := sdkmetric.NewManualReader()
	recorder := tracetest.NewSpanRecorder()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	obs, err := telemetry.New(mp, tp, s.CountRunning)
	if err != nil {
		t.Fatal(err)
	}
	router := app.NewHandler(s, e, l, cfg, mgr)
	call := func(method, path, body string, status int) {
		req := httptest.NewRequest(method, "/v1/environments/"+path, strings.NewReader(body))
		req = req.WithContext(obs.Context(req.Context()))
		req.Header.Set("Authorization", "Bearer "+testAPIKey)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%d: %s", w.Code, w.Body.String())
		}
	}
	call("POST", "", `{"image":"alpine:latest"}`, 201)
	envs, _ := s.List(t.Context(), "")
	id := envs[0].ID
	mock := e.(*engine.MockEngine)
	var engineSpan trace.SpanContext
	mock.ExecFn = func(ctx context.Context, _ string, _ domain.ExecRequest) (io.ReadCloser, error) {
		engineSpan = trace.SpanContextFromContext(ctx)
		return &execIDReadCloser{Reader: bytes.NewReader(nil), execID: "PRIVATE"}, nil
	}
	mock.ExecExitCodeFn = func(context.Context, string) (int, error) { return 42, nil }
	call("POST", id+"/exec", `{"command":["PRIVATE"]}`, 200)
	mock.StopContainerFn = func(context.Context, string) error { return errors.New("stop") }
	call("DELETE", id, "", 500)
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	metrics := map[string]metricdata.Aggregation{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			metrics[m.Name] = m.Data
		}
	}
	if len(metrics) != 4 {
		t.Fatalf("metrics: %v", metrics)
	}
	if metrics["haas.provision.duration"].(metricdata.Histogram[float64]).DataPoints[0].Count != 1 || metrics["haas.environments.active"].(metricdata.Gauge[int64]).DataPoints[0].Value != 0 || metrics["haas.cleanup.failures"].(metricdata.Sum[int64]).DataPoints[0].Value != 1 {
		t.Fatal(metrics)
	}
	exec := metrics["haas.executions"].(metricdata.Sum[int64]).DataPoints[0]
	outcome, _ := exec.Attributes.Value("outcome")
	if exec.Value != 1 || outcome.AsString() != "nonzero" || exec.Attributes.Len() != 1 {
		t.Fatal(exec)
	}
	chain := map[string]sdktrace.ReadOnlySpan{}
	for _, span := range recorder.Ended() {
		if span.SpanContext().TraceID() == engineSpan.TraceID() {
			chain[span.Name()] = span
		}
		for _, secret := range []string{"PRIVATE", id, testAPIKey} {
			if strings.Contains(fmt.Sprint(metrics, span.Name(), span.Attributes(), span.Status(), span.Events()), secret) {
				t.Fatalf("secret exported: %s", secret)
			}
		}
	}
	api, svc, eng := chain["api.request"], chain["service.exec"], chain["engine.exec"]
	if api == nil || svc == nil || eng == nil || svc.Parent().SpanID() != api.SpanContext().SpanID() || eng.Parent().SpanID() != svc.SpanContext().SpanID() || eng.SpanContext().SpanID() != engineSpan.SpanID() {
		t.Fatal(chain)
	}
}
