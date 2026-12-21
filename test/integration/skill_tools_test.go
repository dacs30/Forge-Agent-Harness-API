//go:build integration

package integration

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"haas/pkg/apitypes"
	"haas/pkg/sdk"
)

// TestSkillTools uploads skills as tool-call file maps and runs their scripts,
// covering nested paths and executable bits in a real container.
func TestSkillTools(t *testing.T) {
	srv := httptest.NewServer(setupServer(t))
	defer srv.Close()
	client := sdk.New(srv.URL, integrationAPIKey).ForUser("alice")

	call := func(tool string, args map[string]any) string {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		out, err := client.Dispatch(t.Context(), tool, raw)
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		return out
	}
	files := func(output string) map[string]any {
		return map[string]any{
			"SKILL.md":           "---\nname: demo\ndescription: Demo skill\n---\n",
			"scripts/lib/run.sh": "#!/bin/sh\necho " + output + "\n",
		}
	}

	call("haas_register_skill", map[string]any{"name": "library", "files": files("from-library")})
	env, err := client.CreateEnvironment(t.Context(), apitypes.CreateEnvironmentRequest{Image: "alpine:latest", CPU: 0.5, MemoryMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := client.DestroyEnvironment(t.Context(), env.ID); err != nil {
			t.Error(err)
		}
	}()
	if len(env.SkillFailures) != 0 {
		t.Fatalf("skill failures: %+v", env.SkillFailures)
	}
	call("haas_install_skill", map[string]any{"environment_id": env.ID, "name": "direct", "files": files("from-direct")})

	for _, name := range []string{"library", "direct"} {
		out := call("haas_exec", map[string]any{"environment_id": env.ID, "command": "/root/.claude/skills/" + name + "/scripts/lib/run.sh"})
		if !strings.Contains(out, "from-"+name) {
			t.Errorf("%s script output: %q", name, out)
		}
	}
	installed := call("haas_list_installed_skills", map[string]any{"environment_id": env.ID})
	if strings.Count(installed, "Demo skill") != 2 {
		t.Errorf("installed skills: %s", installed)
	}
}
