package httpapi_test

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"haas/internal/app"
	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/execution"
)

func TestSilentRESTExec(t *testing.T) {
	for _, mode := range []string{"complete", "disconnect", "max lifetime"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, e, l, cfg, mgr := testDeps()
				uid, _ := mgr.UserID(testAPIKey)
				now := time.Now()
				if err := s.Create(t.Context(), &environment.Environment{ID: "env", UserID: uid, Status: environment.StatusRunning, LastUsedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
					t.Fatal(err)
				}
				reader, writer := io.Pipe()
				defer func() { _ = writer.Close() }()
				e.(*engine.MockEngine).ExecFn = func(context.Context, string, execution.Request) (execution.Process, error) {
					return &engine.MockProcess{Stdout: reader}, nil
				}
				router := app.NewHandler(s, e, l, cfg, mgr)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				req := httptest.NewRequestWithContext(ctx, "POST", "/v1/environments/env/exec", strings.NewReader(`{"command":["sleep","3600"]}`))
				req.Header.Set("Authorization", "Bearer "+testAPIKey)
				done := make(chan struct{})
				go func() { defer close(done); router.ServeHTTP(httptest.NewRecorder(), req) }()
				synctest.Wait()
				assertExpired := func(n int) {
					t.Helper()
					rows, err := s.ListExpired(t.Context())
					if err != nil || len(rows) != n {
						t.Fatalf("want %d expired, got %d: %v", n, len(rows), err)
					}
				}
				time.Sleep(21 * time.Minute)
				synctest.Wait()
				assertExpired(0)
				select {
				case <-done:
					t.Fatal("silent exec ended early")
				default:
				}
				if mode == "max lifetime" {
					time.Sleep(40 * time.Minute)
					assertExpired(1)
					return
				}
				if mode == "disconnect" {
					cancel()
				} else {
					if err := writer.Close(); err != nil {
						t.Fatal(err)
					}
				}
				synctest.Wait()
				select {
				case <-done:
				default:
					t.Fatal("reader still blocked")
				}
				assertExpired(0)
				time.Sleep(11 * time.Minute)
				assertExpired(1)
			})
		})
	}
}
