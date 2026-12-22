package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"

	"haas/internal/adapters/storage"
	"haas/internal/app"
	"haas/internal/skill"
	"haas/internal/testkit"
	"haas/pkg/apitypes"
	"haas/pkg/sdk"
)

type listSkillsFailStore struct {
	storage.Store
}

func (listSkillsFailStore) ListSkills(context.Context, string) ([]*skill.Skill, error) {
	return nil, errors.New("secret db error")
}

func postEnvironment(router http.Handler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/environments/", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestCreateEnvironment_Skills(t *testing.T) {
	s, _, l, cfg, mgr := testDeps()
	e := &testkit.Runtime{ExtractArchiveFn: func(_ context.Context, _, dir string, _ io.Reader) error {
		if path.Base(dir) == "broken" {
			return errors.New("secret docker error")
		}
		return nil
	}}
	router := app.NewHandler(s, e, l, cfg, mgr)
	srv := httptest.NewServer(router)
	defer srv.Close()
	client := sdk.New(srv.URL, testAPIKey)
	for name, c := range map[string]*sdk.Client{"good": client, "broken": client, "private": client.ForUser("other")} {
		if _, err := c.RegisterSkill(t.Context(), name, skillArchive(t, map[string]string{"SKILL.md": "x"})); err != nil {
			t.Fatal(err)
		}
	}

	const failure = `"skill_failures":[{"name":"broken","reason":"failed to install skill into container"}]`
	for _, tc := range []struct {
		name, body    string
		code          int
		wantInstalled int
		want          string
	}{
		{"omitted", `{"image":"alpine"}`, 201, 2, failure},
		{"null", `{"image":"alpine","skills":null}`, 201, 2, failure},
		{"empty", `{"image":"alpine","skills":[]}`, 201, 0, `"image":"alpine"}`},
		{"subset", `{"image":"alpine","skills":["good"]}`, 201, 1, `"image":"alpine"}`},
		{"unknown", `{"image":"alpine","skills":["nope"]}`, 400, 0, `"error":"unknown skills: [\"nope\"]"`},
		{"other user's", `{"image":"alpine","skills":["private"]}`, 400, 0, `"error":"unknown skills: [\"private\"]"`},
		{"wrong type", `{"image":"alpine","skills":"good"}`, 400, 0, "invalid JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e.ExtractedArchives = nil
			w := postEnvironment(router, tc.body)
			if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatalf("got %d %s, want %d containing %s", w.Code, w.Body, tc.code, tc.want)
			}
			if len(e.ExtractedArchives) != tc.wantInstalled {
				t.Fatalf("installs %v, want %d", e.ExtractedArchives, tc.wantInstalled)
			}
		})
	}

	// End to end through the SDK: empty stays empty and failures are decoded.
	e.ExtractedArchives = nil
	env, err := client.CreateEnvironment(t.Context(), apitypes.CreateEnvironmentRequest{Image: "alpine", Skills: []string{}})
	if err != nil || len(e.ExtractedArchives) != 0 {
		t.Fatalf("empty selection: %+v, %v, installs %v", env, err, e.ExtractedArchives)
	}
	env, err = client.CreateEnvironment(t.Context(), apitypes.CreateEnvironmentRequest{Image: "alpine"})
	if err != nil || len(env.SkillFailures) != 1 || env.SkillFailures[0].Name != "broken" {
		t.Fatalf("default selection: %+v, %v", env, err)
	}
}

func TestCreateEnvironment_SkillListFailure(t *testing.T) {
	s, e, l, cfg, mgr := testDeps()
	router := app.NewHandler(listSkillsFailStore{s}, e, l, cfg, mgr)

	assertErrorResponse(t, postEnvironment(router, `{"image":"alpine","skills":["a"]}`), http.StatusInternalServerError, "failed to list skills")

	w := postEnvironment(router, `{"image":"alpine"}`)
	var resp apitypes.CreateEnvironmentResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusCreated || len(resp.SkillFailures) != 1 || strings.Contains(resp.SkillFailures[0].Reason, "secret") {
		t.Fatalf("got %d %+v", w.Code, resp)
	}
}
