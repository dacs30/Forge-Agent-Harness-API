package sdk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"haas/pkg/apitypes"
)

func TestSkillsSelectionIsPreserved(t *testing.T) {
	var body map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = nil
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"id":"env_1","status":"running","image":"alpine","skill_failures":[{"name":"pdf","reason":"boom"}]}`)) //nolint:errcheck
	}))
	defer srv.Close()
	client := New(srv.URL, "key")

	// want is the encoded skills field; "" means absent.
	for _, tc := range []struct {
		name   string
		skills []string
		want   string
	}{
		{"nil", nil, ""},
		{"empty", []string{}, "[]"},
		{"subset", []string{"pdf"}, `["pdf"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := apitypes.CreateEnvironmentRequest{Image: "alpine", Skills: tc.skills}
			env, err := client.CreateEnvironment(t.Context(), req)
			if err != nil || len(env.SkillFailures) != 1 || env.SkillFailures[0].Name != "pdf" {
				t.Fatalf("create: %+v, %v", env, err)
			}
			if got := string(body["skills"]); got != tc.want {
				t.Fatalf("create sent %q, want %q", got, tc.want)
			}
			if _, err := client.RestoreSnapshot(t.Context(), "snap", req); err != nil {
				t.Fatal(err)
			}
			if got := string(body["skills"]); got != tc.want {
				t.Fatalf("restore sent %q, want %q", got, tc.want)
			}
		})
	}

	for _, tool := range []string{"haas_create_environment", "haas_restore_snapshot"} {
		for arg, want := range map[string]string{
			``:                  "",
			`,"skills":null`:    "",
			`,"skills":[]`:      "[]",
			`,"skills":["pdf"]`: `["pdf"]`,
		} {
			t.Run(tool+arg, func(t *testing.T) {
				text, err := client.Dispatch(t.Context(), tool, json.RawMessage(`{"snapshot_id":"snap"`+arg+`}`))
				if err != nil {
					t.Fatal(err)
				}
				if got := string(body["skills"]); got != want {
					t.Fatalf("sent %q, want %q", got, want)
				}
				if !strings.Contains(text, "Skills not installed:\n- pdf: boom") {
					t.Fatalf("failures missing from result:\n%s", text)
				}
			})
		}
	}
}
