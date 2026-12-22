package docker

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/docker/docker/client"

	"haas/internal/environment"
	"haas/internal/platform/config"
)

func TestDockerInventoryAndForeignRemoval(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected modification: %s", r.Method)
			return
		}
		if r.URL.Path == "/v1.47/containers/json" {
			if r.URL.Query().Get("all") != "1" {
				t.Error("must include stopped containers")
			}
			_, _ = io.WriteString(w, `[{"Id":"live","Names":["/haas-env_live"],"State":"exited","Labels":{"haas.managed":"true","haas.environment.id":"env_live","haas.deployment.id":"mine"}},{"Id":"foreign","Names":["/haas-env_other"],"Labels":{"haas.managed":"true","haas.environment.id":"env_other","haas.deployment.id":"other"}}]`)
			return
		}
		_, _ = io.WriteString(w, `{"Id":"foreign","Name":"/haas-env_other","Config":{"Labels":{"haas.managed":"true","haas.environment.id":"env_other","haas.deployment.id":"other"}}}`)
	}))
	defer server.Close()
	cli, err := client.NewClientWithOpts(client.WithHost("tcp://"+server.Listener.Addr().String()), client.WithVersion("1.47"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Close() }()
	eng := Engine{client: cli, logger: slog.Default(), config: &config.Config{DeploymentID: "mine"}}
	rows, err := eng.Containers(t.Context())
	if err != nil || len(rows) != 2 || !rows[0].Owned || rows[0].State != "exited" || rows[1].Owned {
		t.Fatalf("unexpected inventory: %+v %v", rows, err)
	}
	if eng.StopContainer(t.Context(), "foreign") == nil {
		t.Fatal("foreign removal must be refused")
	}
}

func TestStopContainerRemovalErrors(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					_, _ = io.WriteString(w, `{"Id":"container-test","Name":"/haas-env_test","Config":{"Labels":{"haas.managed":"true","haas.environment.id":"env_test","haas.deployment.id":"mine"}}}`)
					return
				}
				if r.Method == http.MethodDelete {
					http.Error(w, http.StatusText(status), status)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			cli, err := client.NewClientWithOpts(client.WithHost("tcp://"+server.Listener.Addr().String()), client.WithVersion("1.47"))
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			eng := Engine{client: cli, logger: slog.Default(), config: &config.Config{DeploymentID: "mine"}}
			err = eng.StopContainer(t.Context(), "container-test")
			if (err != nil) != (status != http.StatusNotFound) {
				t.Fatalf("remove returned HTTP %d, got error %v", status, err)
			}
		})
	}
}

func TestContainerConfig_DefaultsToWorkspace(t *testing.T) {
	env := &environment.Environment{
		ID: "env_test",
		Spec: environment.Spec{
			Image: "alpine:latest",
			EnvVars: map[string]string{
				"FOO": "bar",
			},
		},
	}

	cfg := containerConfig(env, "mine")
	if cfg.Labels["haas.deployment.id"] != "mine" {
		t.Fatal("missing deployment label")
	}
	for _, owner := range []string{"", "other", "mine"} {
		if ownsContainer(cfg.Labels, "/haas-env_test", owner) != (owner == "mine") {
			t.Fatalf("incorrect ownership for %q", owner)
		}
	}
	if ownsContainer(cfg.Labels, "/copy", "mine") {
		t.Fatal("inherited labels do not prove ownership")
	}
	delete(cfg.Labels, "haas.managed")
	if ownsContainer(cfg.Labels, "/haas-env_test", "mine") {
		t.Fatal("unmanaged container")
	}

	if cfg.WorkingDir != "/workspace" {
		t.Fatalf("WorkingDir: want /workspace, got %q", cfg.WorkingDir)
	}
	if cfg.Labels["haas.environment.id"] != env.ID {
		t.Fatalf("environment label: want %q, got %q", env.ID, cfg.Labels["haas.environment.id"])
	}
	if len(cfg.Env) != 1 || cfg.Env[0] != "FOO=bar" {
		t.Fatalf("Env: want [FOO=bar], got %#v", cfg.Env)
	}
}
