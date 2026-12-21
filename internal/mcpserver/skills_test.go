package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func TestCreateAndRestore_ForwardSkills(t *testing.T) {
	var body map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = nil
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"id":"env_1","status":"running","image":"alpine","skill_failures":[{"name":"pdf","reason":"boom"},{"reason":"no list"}]}`)) //nolint:errcheck
	}))
	defer srv.Close()
	s := New(srv.URL, []string{"key"})

	for tool, handler := range map[string]func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error){
		"create":  s.handleCreateEnvironment,
		"restore": s.handleRestoreSnapshot,
	} {
		// want is the forwarded JSON: "" means absent, "error" means rejected locally.
		for arg, want := range map[string]string{
			``:                  "",
			`,"skills":null`:    "",
			`,"skills":[]`:      "[]",
			`,"skills":["pdf"]`: `["pdf"]`,
			`,"skills":"[]"`:    "error",
			`,"skills":[1]`:     "error",
		} {
			t.Run(tool+arg, func(t *testing.T) {
				var req mcp.CallToolRequest
				raw := `{"params":{"arguments":{"image":"alpine","snapshot_id":"snap"` + arg + `}}}`
				if err := json.Unmarshal([]byte(raw), &req); err != nil {
					t.Fatal(err)
				}
				body = nil
				result, err := handler(t.Context(), req)
				if err != nil {
					t.Fatal(err)
				}
				if want == "error" {
					if !result.IsError || body != nil {
						t.Fatalf("expected local rejection, got %+v, body %v", result, body)
					}
					return
				}
				if got := string(body["skills"]); got != want {
					t.Fatalf("forwarded skills %q, want %q", got, want)
				}
				if text := toolResultText(t, result); !strings.Contains(text, "Skills not installed:\n- pdf: boom\n- no list") {
					t.Fatalf("failures missing from result:\n%s", text)
				}
			})
		}
	}
}
