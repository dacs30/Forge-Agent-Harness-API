package httpapi_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"haas/internal/app"
	"haas/internal/engine"
	"haas/internal/execution"
)

func TestExecLogPrivacy(t *testing.T) {
	s, e, _, cfg, mgr := testDeps()
	user, _ := mgr.UserID(testAPIKey)
	seedAPIFileEnv(t, s, "env_test", user)
	e.(*engine.MockEngine).ExecFn = func(context.Context, string, execution.Request) (execution.Process, error) {
		return nil, errors.New("engine echoed PRIVATE")
	}
	var log bytes.Buffer
	router := app.NewHandler(s, e, slog.New(slog.NewJSONHandler(&log, nil)), cfg, mgr)
	req := httptest.NewRequest("POST", "/v1/environments/env_test/exec", strings.NewReader(`{"command":["PRIVATE"],"working_dir":"PRIVATE"}`))
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != 500 || strings.Contains(log.String()+w.Body.String(), "PRIVATE") {
		t.Fatalf("%d: %s %s", w.Code, log.String(), w.Body.String())
	}
}
