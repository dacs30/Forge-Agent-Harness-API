package mcpserver_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/mark3labs/mcp-go/mcp"

	"haas/internal/adapters/mcpserver"
	"haas/internal/adapters/storage/memory"
	"haas/internal/app"
	"haas/internal/engine"
	"haas/internal/platform/auth"
	"haas/internal/platform/config"
	"haas/pkg/apitypes"
	"haas/pkg/sdk"
)

// parityInventory lists every REST operation with the MCP tools, Go client methods
// and SDK dispatcher tools that expose it (space-separated when there are several).
// To add an operation, add one line here and one row to docs/parity.md. An empty
// column is an intentional gap and needs a reason in the last column.
var parityInventory = []struct{ route, mcp, client, agent, reason string }{
	{"GET /healthz", "", "", "", "infrastructure probe"},
	{"POST /v1/environments", "haas_create_environment haas_restore_snapshot", "CreateEnvironment RestoreSnapshot", "haas_create_environment haas_restore_snapshot", ""},
	{"GET /v1/environments", "haas_list_environments", "ListEnvironments", "haas_list_environments", ""},
	{"GET /v1/environments/{id}", "haas_get_environment", "GetEnvironment", "haas_get_environment", ""},
	{"DELETE /v1/environments/{id}", "haas_destroy_environment", "DestroyEnvironment", "haas_destroy_environment", ""},
	{"POST /v1/environments/{id}/exec", "haas_exec", "Exec ExecStream", "haas_exec", ""},
	{"GET /v1/environments/{id}/exec/ws", "", "", "", "interactive terminal does not fit a tool call; SDK has no WebSocket dependency"},
	{"POST /v1/environments/{id}/jobs", "haas_start_job", "StartJob", "haas_start_job", ""},
	{"GET /v1/environments/{id}/jobs", "haas_list_jobs", "ListJobs", "haas_list_jobs", ""},
	{"GET /v1/environments/{id}/jobs/{jobID}", "haas_get_job", "GetJob", "haas_get_job", ""},
	{"GET /v1/environments/{id}/jobs/{jobID}/logs", "haas_get_job_logs", "GetJobLogs", "haas_get_job_logs", ""},
	{"POST /v1/environments/{id}/jobs/{jobID}/cancel", "haas_cancel_job", "CancelJob", "haas_cancel_job", ""},
	{"GET /v1/environments/{id}/files", "haas_list_files", "ListFiles", "haas_list_files", ""},
	{"GET /v1/environments/{id}/files/content", "haas_read_file", "ReadFile", "haas_read_file", ""},
	{"PUT /v1/environments/{id}/files/content", "haas_write_file", "WriteFile", "haas_write_file", ""},
	{"POST /v1/environments/{id}/snapshots", "haas_create_snapshot", "CreateSnapshot", "haas_create_snapshot", ""},
	{"POST /v1/environments/{id}/skills", "haas_install_skill", "InstallSkillToEnvironment", "haas_install_skill", ""},
	{"GET /v1/environments/{id}/skills", "haas_list_installed_skills", "ListInstalledSkills", "haas_list_installed_skills", ""},
	{"GET /v1/snapshots", "haas_list_snapshots", "ListSnapshots", "haas_list_snapshots", ""},
	{"GET /v1/snapshots/{id}", "haas_get_snapshot", "GetSnapshot", "haas_get_snapshot", ""},
	{"DELETE /v1/snapshots/{id}", "haas_delete_snapshot", "DeleteSnapshot", "haas_delete_snapshot", ""},
	{"POST /v1/skills", "haas_register_skill", "RegisterSkill", "haas_register_skill", ""},
	{"GET /v1/skills", "haas_list_skills", "ListSkills", "haas_list_skills", ""},
	{"GET /v1/skills/{id}", "haas_get_skill", "GetSkill", "haas_get_skill", ""},
	{"DELETE /v1/skills/{id}", "haas_delete_skill", "DeleteSkill", "haas_delete_skill", ""},
	{"GET /v1/tenant/environments", "haas_list_tenant_environments", "ListTenantEnvironments", "", "would widen an end-user agent's scope"},
	{"GET /v1/tenant/snapshots", "haas_list_tenant_snapshots", "ListTenantSnapshots", "", "would widen an end-user agent's scope"},
	{"GET /v1/tenant/skills", "haas_list_tenant_skills", "ListTenantSkills", "", "would widen an end-user agent's scope"},
}

// clientHelpers are exported sdk.Client methods that are not REST operations.
var clientHelpers = []string{"Dispatch", "ForUser"}

// mcpOnlyArgs and agentOnlyArgs declare intentional argument differences between
// tools that exist on both surfaces.
var (
	mcpOnlyArgs   = map[string][]string{"*": {"user_id"}}
	agentOnlyArgs = map[string][]string{"haas_create_environment": {"snapshot_id"}}
)

// sampleArgs holds a valid value for the arguments of every tool.
var sampleArgs = map[string]any{
	"environment_id": "env_1",
	"snapshot_id":    "snap_1",
	"skill_id":       "skill_1",
	"job_id":         "job_1",
	"image":          "alpine",
	"command":        "true",
	"path":           "/tmp/f",
	"content":        "hello",
	"name":           "demo",
	"files":          map[string]any{"SKILL.md": "# demo"},
}

const parityKey = "parity-key"

// newRESTRouter returns the real REST router over an in-memory store and mock engine.
func newRESTRouter(t *testing.T, e engine.Engine) chi.Router {
	t.Helper()
	cfg := config.Load()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := memory.New(cfg.IdleTimeout, cfg.MaxLifetime)
	h := app.NewHandler(s, e, logger, cfg, auth.New([]string{parityKey}))
	router, ok := h.(chi.Router)
	if !ok {
		t.Fatalf("NewRouter returned %T, want chi.Router", h)
	}
	return router
}

// column collects the names in one inventory column, mapped to their route.
func column(t *testing.T, pick func(i int) string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for i, op := range parityInventory {
		for _, name := range strings.Fields(pick(i)) {
			if prev, dup := out[name]; dup {
				t.Errorf("%s is listed for both %s and %s", name, prev, op.route)
			}
			out[name] = op.route
		}
	}
	return out
}

func mcpColumn(t *testing.T) map[string]string {
	return column(t, func(i int) string { return parityInventory[i].mcp })
}

func agentColumn(t *testing.T) map[string]string {
	return column(t, func(i int) string { return parityInventory[i].agent })
}

func assertSameNames(t *testing.T, what string, got, want []string) {
	t.Helper()
	for _, name := range got {
		if !slices.Contains(want, name) {
			t.Errorf("%s %q has no parity decision; add it to parityInventory and docs/parity.md", what, name)
		}
	}
	for _, name := range want {
		if !slices.Contains(got, name) {
			t.Errorf("%s %q is in parityInventory but does not exist", what, name)
		}
	}
}

func TestParity_RoutesMatchInventory(t *testing.T) {
	var got, want []string
	err := chi.Walk(newRESTRouter(t, &engine.MockEngine{}), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		got = append(got, method+" "+strings.TrimSuffix(route, "/"))
		return nil
	})
	if err != nil {
		t.Fatalf("walk routes: %v", err)
	}
	for _, op := range parityInventory {
		if slices.Contains(want, op.route) {
			t.Errorf("%s is listed twice", op.route)
		}
		want = append(want, op.route)
		if (op.mcp == "" || op.client == "" || op.agent == "") && op.reason == "" {
			t.Errorf("%s has a gap without a reason", op.route)
		}
	}
	assertSameNames(t, "REST route", got, want)
}

func TestParity_SurfacesMatchInventory(t *testing.T) {
	registered := mcpserver.New("http://unused", nil).MCP().ListTools()
	assertSameNames(t, "MCP tool", slices.Collect(maps.Keys(registered)), slices.Collect(maps.Keys(mcpColumn(t))))

	var defs []string
	for _, def := range sdk.Tools() {
		if slices.Contains(defs, def.Name) {
			t.Errorf("sdk.Tools() defines %s twice", def.Name)
		}
		defs = append(defs, def.Name)
	}
	assertSameNames(t, "SDK tool", defs, slices.Collect(maps.Keys(agentColumn(t))))

	var methods []string
	for m := range reflect.TypeFor[*sdk.Client]().Methods() {
		if !slices.Contains(clientHelpers, m.Name) {
			methods = append(methods, m.Name)
		}
	}
	client := column(t, func(i int) string { return parityInventory[i].client })
	assertSameNames(t, "Go client method", methods, slices.Collect(maps.Keys(client)))
}

func TestParity_DocMatchesInventory(t *testing.T) {
	doc, err := os.ReadFile("../../../docs/parity.md")
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	for line := range strings.Lines(string(doc)) {
		if cells := strings.Split(line, "|"); len(cells) == 6 && strings.Contains(cells[1], "`") {
			rows[strings.Trim(cells[1], " `")] = strings.Join(cells[2:5], "|")
		}
	}
	cell := func(names string) string {
		if names == "" {
			return "none"
		}
		return "`" + strings.Join(strings.Fields(names), "`, `") + "`"
	}
	for _, op := range parityInventory {
		row, ok := rows[op.route]
		if !ok {
			t.Errorf("docs/parity.md has no row for %s", op.route)
			continue
		}
		delete(rows, op.route)
		got := strings.Split(row, "|")
		for i, want := range []string{cell(op.mcp), cell(op.client), cell(op.agent)} {
			text := strings.TrimSpace(got[i])
			if text != want && !(want == "none" && strings.HasPrefix(text, "none (")) {
				t.Errorf("docs/parity.md %s: got %q, want %q", op.route, text, want)
			}
		}
	}
	for route := range rows {
		t.Errorf("docs/parity.md documents %s, which is not in parityInventory", route)
	}
}

// TestParity_ToolsReachTheirRoute calls every tool and checks that its first request
// matches the REST route it is listed under, with the right end-user scope.
func TestParity_ToolsReachTheirRoute(t *testing.T) {
	router := newRESTRouter(t, &engine.MockEngine{})
	var gotRoute, gotUser string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotRoute == "" {
			rctx := chi.NewRouteContext()
			if router.Match(rctx, r.Method, r.URL.Path) {
				gotRoute = r.Method + " " + strings.TrimSuffix(rctx.RoutePattern(), "/")
			} else {
				gotRoute = "unrouted " + r.Method + " " + r.URL.Path
			}
			gotUser = r.Header.Get("X-Haas-User-ID")
		}
		w.WriteHeader(http.StatusTeapot) // only the request matters here
	}))
	defer srv.Close()

	check := func(t *testing.T, wantRoute, wantUser string) {
		t.Helper()
		if gotRoute != wantRoute {
			t.Errorf("route: got %q, want %q", gotRoute, wantRoute)
		}
		if gotUser != wantUser {
			t.Errorf("X-Haas-User-ID: got %q, want %q", gotUser, wantUser)
		}
	}

	server := mcpserver.New(srv.URL, []string{parityKey})
	for name, route := range mcpColumn(t) {
		t.Run("mcp/"+name, func(t *testing.T) {
			tool := server.MCP().GetTool(name)
			if tool == nil {
				t.Fatal("not registered")
			}
			gotRoute, gotUser = "", ""
			args := maps.Clone(sampleArgs)
			args["user_id"] = "alice"
			req := mcp.CallToolRequest{Params: mcp.CallToolParams{Name: name, Arguments: args}}
			if _, err := tool.Handler(context.Background(), req); err != nil {
				t.Fatalf("handler: %v", err)
			}
			wantUser := "alice"
			if strings.HasPrefix(route, "GET /v1/tenant/") {
				wantUser = "" // tenant tools always act as the service owner
			}
			check(t, route, wantUser)
		})
	}

	input, err := json.Marshal(sampleArgs)
	if err != nil {
		t.Fatal(err)
	}
	alice := sdk.New(srv.URL, parityKey).ForUser("alice")
	for name, route := range agentColumn(t) {
		t.Run("agent/"+name, func(t *testing.T) {
			gotRoute, gotUser = "", ""
			if _, err := alice.Dispatch(context.Background(), name, input); err != nil && strings.Contains(err.Error(), "unknown tool") {
				t.Fatal(err)
			}
			check(t, route, "alice")
		})
	}
}

func TestParity_DispatcherRejectsTenantTools(t *testing.T) {
	client := sdk.New("http://unused", parityKey)
	for name, route := range mcpColumn(t) {
		if !strings.Contains(route, "/v1/tenant/") {
			continue
		}
		if _, err := client.Dispatch(context.Background(), name, json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Errorf("%s: got %v, want unknown tool error", name, err)
		}
	}
}

func TestParity_ToolArguments(t *testing.T) {
	registered := mcpserver.New("http://unused", nil).MCP().ListTools()
	var createArgs []string
	for _, def := range sdk.Tools() {
		var agent mcp.ToolInputSchema
		if err := json.Unmarshal(def.InputSchema, &agent); err != nil {
			t.Errorf("%s: invalid input schema: %v", def.Name, err)
			continue
		}
		if def.Name == "haas_create_environment" {
			createArgs = slices.Collect(maps.Keys(agent.Properties))
		}
		for _, arg := range agent.Required {
			if _, ok := agent.Properties[arg]; !ok {
				t.Errorf("%s requires undefined argument %q", def.Name, arg)
			}
		}
		tool, ok := registered[def.Name]
		if !ok {
			continue
		}
		for arg := range agent.Properties {
			if _, ok := tool.Tool.InputSchema.Properties[arg]; !ok && !slices.Contains(agentOnlyArgs[def.Name], arg) {
				t.Errorf("%s: argument %q is missing from the MCP tool", def.Name, arg)
			}
		}
		for arg := range tool.Tool.InputSchema.Properties {
			allowed := slices.Contains(mcpOnlyArgs["*"], arg) || slices.Contains(mcpOnlyArgs[def.Name], arg)
			if _, ok := agent.Properties[arg]; !ok && !allowed {
				t.Errorf("%s: argument %q is missing from the SDK tool", def.Name, arg)
			}
		}
	}

	var createFields []string
	for _, f := range reflect.VisibleFields(reflect.TypeFor[apitypes.CreateEnvironmentRequest]()) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		createFields = append(createFields, name)
	}
	assertSameNames(t, "haas_create_environment argument", createArgs, createFields)
}
