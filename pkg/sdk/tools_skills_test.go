package sdk

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type packedFile struct {
	content string
	mode    int64
}

func unpack(t *testing.T, archive []byte) map[string]packedFile {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatalf("gzip: %v", err)
	}
	out := map[string]packedFile{}
	for tr := tar.NewReader(gz); ; {
		hdr, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("tar: %v", err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("tar body: %v", err)
		}
		out[hdr.Name] = packedFile{string(data), hdr.Mode}
	}
}

func TestPackSkill(t *testing.T) {
	archive, err := PackSkill(map[string]string{"./SKILL.md": "# hi", "scripts/run.sh": "#!/bin/sh\n"})
	if err != nil {
		t.Fatal(err)
	}
	got := unpack(t, archive)
	want := map[string]packedFile{"SKILL.md": {"# hi", 0o644}, "scripts/run.sh": {"#!/bin/sh\n", 0o755}}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for name, f := range want {
		if got[name] != f {
			t.Errorf("%s: got %+v, want %+v", name, got[name], f)
		}
	}
}

func TestPackSkill_Rejects(t *testing.T) {
	tooMany := map[string]string{}
	for i := range MaxSkillFiles {
		tooMany["f"+strings.Repeat("x", i%200)+string(rune('a'+i/200))] = ""
	}
	tests := []struct {
		name, want string
		files      map[string]string
	}{
		{"no manifest", `top-level "SKILL.md"`, map[string]string{"demo/SKILL.md": ""}},
		{"nil", `top-level "SKILL.md"`, nil},
		{"absolute", "invalid skill file path", map[string]string{"/etc/passwd": ""}},
		{"traversal", "invalid skill file path", map[string]string{"../x": ""}},
		{"inner traversal", "invalid skill file path", map[string]string{"a/../../x": ""}},
		{"backslash", "invalid skill file path", map[string]string{`a\b`: ""}},
		{"control character", "invalid skill file path", map[string]string{"a\nb": ""}},
		{"empty path", "invalid skill file path", map[string]string{"": ""}},
		{"directory", "invalid skill file path", map[string]string{"scripts/": ""}},
		{"long path", "longer than", map[string]string{strings.Repeat("a", 256): ""}},
		{"duplicate", "duplicate", map[string]string{"a": "", "./a": ""}},
		{"file and directory", "both a file and a directory", map[string]string{"a": "", "a/b/c": ""}},
		{"too large", "too large", map[string]string{"a": strings.Repeat("x", MaxSkillBytes)}},
		{"too many", "too many", tooMany},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name != "no manifest" && tc.files != nil {
				tc.files["SKILL.md"] = "# hi"
			}
			if _, err := PackSkill(tc.files); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

// TestDispatch_NewTools checks the exact request each tool sends and its output.
func TestDispatch_NewTools(t *testing.T) {
	const files = `"files":{"SKILL.md":"# hi"}`
	tests := []struct {
		tool, input, method, uri string
		status                   int
		response, want           string
		upload                   bool
	}{
		{"haas_register_skill", `{"name":"demo",` + files + `}`, "POST", "/v1/skills?name=demo", 201, `{"id":"skill_1","name":"demo"}`, "ID: skill_1", true},
		{"haas_install_skill", `{"environment_id":"env_1","name":"demo",` + files + `}`, "POST", "/v1/environments/env_1/skills?name=demo", 204, "", "installed in environment env_1", true},
		{"haas_list_skills", `{}`, "GET", "/v1/skills", 200, `[{"id":"skill_1"}]`, "skill_1", false},
		{"haas_list_skills", `{}`, "GET", "/v1/skills", 200, `[]`, "No skills registered.", false},
		{"haas_get_skill", `{"skill_id":"skill_1"}`, "GET", "/v1/skills/skill_1", 200, `{"id":"skill_1"}`, "skill_1", false},
		{"haas_delete_skill", `{"skill_id":"skill_1"}`, "DELETE", "/v1/skills/skill_1", 204, "", "Skill skill_1 deleted.", false},
		{"haas_list_installed_skills", `{"environment_id":"env_1"}`, "GET", "/v1/environments/env_1/skills", 200, `[{"name":"demo"}]`, "demo", false},
		{"haas_get_snapshot", `{"snapshot_id":"snap_1"}`, "GET", "/v1/snapshots/snap_1", 200, `{"id":"snap_1"}`, "snap_1", false},
	}
	for _, tc := range tests {
		t.Run(tc.tool, func(t *testing.T) {
			var body []byte
			var method, uri, user string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				method, uri, user = r.Method, r.URL.RequestURI(), r.Header.Get("X-Haas-User-ID")
				body, _ = io.ReadAll(r.Body)
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.response) //nolint:errcheck
			}))
			defer srv.Close()

			got, err := New(srv.URL, "key").ForUser("alice").Dispatch(context.Background(), tc.tool, json.RawMessage(tc.input))
			if err != nil {
				t.Fatal(err)
			}
			if method != tc.method || uri != tc.uri || user != "alice" {
				t.Errorf("request: %s %s as %q, want %s %s as alice", method, uri, user, tc.method, tc.uri)
			}
			if !strings.Contains(got, tc.want) {
				t.Errorf("result %q does not contain %q", got, tc.want)
			}
			if tc.upload {
				if f := unpack(t, body)["SKILL.md"]; f.content != "# hi" {
					t.Errorf("uploaded SKILL.md: %+v", f)
				}
			} else if len(body) != 0 {
				t.Errorf("unexpected body %q", body)
			}
		})
	}
}

func TestDispatch_NewToolsRejectBadInput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL)
	}))
	defer srv.Close()
	c := New(srv.URL, "key")

	tests := []struct{ tool, input, want string }{
		{"haas_register_skill", `{"files":{"SKILL.md":""}}`, "name is required"},
		{"haas_register_skill", `{"name":"demo"}`, "files is required"},
		{"haas_register_skill", `{"name":"demo","files":{"SKILL.md":{"a":1}}}`, "parse input"},
		{"haas_install_skill", `{"name":"demo","files":{"SKILL.md":""}}`, "environment_id is required"},
		{"haas_get_skill", `{}`, "skill_id is required"},
		{"haas_get_skill", `{"skill_id":"../tenant/skills"}`, "invalid skill_id"},
		{"haas_get_skill", `{"skill_id":".."}`, "invalid skill_id"},
		{"haas_delete_skill", `{}`, "skill_id is required"},
		{"haas_list_installed_skills", `{}`, "environment_id is required"},
		{"haas_get_snapshot", `{}`, "snapshot_id is required"},
	}
	for _, tc := range tests {
		if _, err := c.Dispatch(context.Background(), tc.tool, json.RawMessage(tc.input)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s %s: got %v, want error containing %q", tc.tool, tc.input, err, tc.want)
		}
	}
}

func TestDispatch_RestoreSnapshotForwardsEnvVars(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"id":"env_1"}`) //nolint:errcheck
	}))
	defer srv.Close()

	_, err := New(srv.URL, "key").Dispatch(context.Background(), "haas_restore_snapshot", json.RawMessage(`{"snapshot_id":"snap_1","env_vars":{"A":"b"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"env_vars":{"A":"b"},"snapshot_id":"snap_1"}`; body != want {
		t.Fatalf("body: got %s, want %s", body, want)
	}
}

func TestListTenantMethods(t *testing.T) {
	var uri string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uri = r.URL.RequestURI()
		w.WriteHeader(status)
		if status == http.StatusOK {
			io.WriteString(w, `[{"id":"x","user_id":"u"}]`) //nolint:errcheck
		} else {
			io.WriteString(w, `{"error":"boom"}`) //nolint:errcheck
		}
	}))
	defer srv.Close()
	c, ctx := New(srv.URL, "key"), context.Background()

	envs, err := c.ListTenantEnvironments(ctx)
	if err != nil || uri != "/v1/tenant/environments" || len(envs) != 1 || envs[0].UserID != "u" {
		t.Errorf("environments: %v %v via %s", envs, err, uri)
	}
	snaps, err := c.ListTenantSnapshots(ctx)
	if err != nil || uri != "/v1/tenant/snapshots" || len(snaps) != 1 || snaps[0].UserID != "u" {
		t.Errorf("snapshots: %v %v via %s", snaps, err, uri)
	}
	skills, err := c.ListTenantSkills(ctx)
	if err != nil || uri != "/v1/tenant/skills" || len(skills) != 1 || skills[0].UserID != "u" {
		t.Errorf("skills: %v %v via %s", skills, err, uri)
	}

	status = http.StatusInternalServerError
	if _, err := c.ListTenantSkills(ctx); err == nil || err.Error() != "boom" {
		t.Errorf("error: got %v", err)
	}
}
