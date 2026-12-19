package engine

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/docker/docker/client"

	"haas/internal/domain"
)

func TestStopContainerRemovalErrors(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			eng := DockerEngine{client: cli, logger: slog.Default()}
			err = eng.StopContainer(t.Context(), "container-test")
			if (err != nil) != (status != http.StatusNotFound) {
				t.Fatalf("remove returned HTTP %d, got error %v", status, err)
			}
		})
	}
}

func TestContainerConfig_DefaultsToWorkspace(t *testing.T) {
	env := &domain.Environment{
		ID: "env_test",
		Spec: domain.EnvironmentSpec{
			Image: "alpine:latest",
			EnvVars: map[string]string{
				"FOO": "bar",
			},
		},
	}

	cfg := containerConfig(env)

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
