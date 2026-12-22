package mcpserver_test

import (
	"archive/tar"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

	"haas/internal/adapters/mcpserver"
	"haas/internal/engine"
	"haas/pkg/apitypes"
)

func callTool(t *testing.T, s *mcpserver.Server, name string, args map[string]any) (string, bool) {
	t.Helper()
	tool := s.MCP().GetTool(name)
	if tool == nil {
		t.Fatalf("%s is not registered", name)
	}
	result, err := tool.Handler(context.Background(), mcp.CallToolRequest{Params: mcp.CallToolParams{Name: name, Arguments: args}})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return result.Content[0].(mcp.TextContent).Text, result.IsError
}

func mustCallTool(t *testing.T, s *mcpserver.Server, name string, args map[string]any) string {
	t.Helper()
	text, isErr := callTool(t, s, name, args)
	if isErr {
		t.Fatalf("%s failed: %s", name, text)
	}
	return text
}

// TestSkillTools_AgainstRESTServer runs the skill tools against the real router, so
// packed archives pass the server's own validation and user scoping is enforced.
func TestSkillTools_AgainstRESTServer(t *testing.T) {
	extracted := map[string]map[string]string{} // install dir -> file -> content
	e := &engine.MockEngine{ExtractArchiveFn: func(_ context.Context, _, dir string, r io.Reader) error {
		files := map[string]string{}
		for tr := tar.NewReader(r); ; {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			data, err := io.ReadAll(tr)
			if err != nil {
				return err
			}
			files[hdr.Name] = string(data)
		}
		extracted[dir] = files
		return nil
	}}
	t.Setenv("HAAS_SKILLS_DIR", "/skills")
	srv := httptest.NewServer(newRESTRouter(t, e))
	defer srv.Close()
	s := mcpserver.New(srv.URL, []string{parityKey})

	files := map[string]any{"SKILL.md": "# demo", "scripts/run.sh": "#!/bin/sh\necho hi"}
	mustCallTool(t, s, "haas_register_skill", map[string]any{"user_id": "alice", "name": "library", "files": files})

	var skills []apitypes.Skill
	list := mustCallTool(t, s, "haas_list_skills", map[string]any{"user_id": "alice"})
	if err := json.Unmarshal([]byte(list), &skills); err != nil || len(skills) != 1 || skills[0].Name != "library" {
		t.Fatalf("alice's skills: %s (%v)", list, err)
	}
	id := skills[0].ID
	if got := mustCallTool(t, s, "haas_list_skills", map[string]any{"user_id": "bob"}); got != "No skills registered." {
		t.Fatalf("bob sees %s", got)
	}
	if text, isErr := callTool(t, s, "haas_get_skill", map[string]any{"user_id": "bob", "skill_id": id}); !isErr {
		t.Fatalf("bob can read alice's skill: %s", text)
	}
	if got := mustCallTool(t, s, "haas_list_tenant_skills", nil); !strings.Contains(got, id) {
		t.Fatalf("tenant list is missing %s: %s", id, got)
	}

	created := mustCallTool(t, s, "haas_create_environment", map[string]any{"user_id": "alice", "image": "alpine"})
	_, rest, _ := strings.Cut(created, "ID: ")
	envID, _, _ := strings.Cut(rest, "\n")
	mustCallTool(t, s, "haas_install_skill", map[string]any{"user_id": "alice", "environment_id": envID, "name": "adhoc", "files": files})
	for _, dir := range []string{"/skills/library", "/skills/adhoc"} {
		if got := extracted[dir]; got["SKILL.md"] != "# demo" || got["scripts/run.sh"] != "#!/bin/sh\necho hi" {
			t.Errorf("%s: extracted %v", dir, got)
		}
	}

	// The server stays authoritative for anything the tool layer lets through.
	if text, isErr := callTool(t, s, "haas_register_skill", map[string]any{"name": "../evil", "files": files}); !isErr || !strings.Contains(text, "invalid skill name") {
		t.Errorf("bad name: got %q", text)
	}

	mustCallTool(t, s, "haas_delete_skill", map[string]any{"user_id": "alice", "skill_id": id})
	if got := mustCallTool(t, s, "haas_list_skills", map[string]any{"user_id": "alice"}); got != "No skills registered." {
		t.Fatalf("after delete: %s", got)
	}
}

func TestSDKTools_RequiredArguments(t *testing.T) {
	s := mcpserver.New("http://unused.invalid", []string{parityKey})
	for name := range mcpserver.SDKTools {
		tool := s.MCP().GetTool(name)
		if tool == nil {
			t.Errorf("%s is not registered", name)
			continue
		}
		for _, missing := range tool.Tool.InputSchema.Required {
			args := map[string]any{}
			for _, arg := range tool.Tool.InputSchema.Required {
				if arg != missing {
					args[arg] = sampleArgs[arg]
				}
			}
			text, isErr := callTool(t, s, name, args)
			if !isErr || !strings.Contains(text, missing+" is required") {
				t.Errorf("%s without %s: got %q", name, missing, text)
			}
		}
	}
}

func TestRestoreSnapshot_ForwardsEnvVars(t *testing.T) {
	var got apitypes.CreateEnvironmentRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got) //nolint:errcheck
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"id":"env_1"}`)) //nolint:errcheck
	}))
	defer srv.Close()

	mustCallTool(t, mcpserver.New(srv.URL, nil), "haas_restore_snapshot", map[string]any{
		"snapshot_id": "snap_1", "env_vars": map[string]any{"A": "b", "N": 1},
	})
	if got.SnapshotID != "snap_1" || got.EnvVars["A"] != "b" || got.EnvVars["N"] != "1" {
		t.Fatalf("request: %+v", got)
	}
}
