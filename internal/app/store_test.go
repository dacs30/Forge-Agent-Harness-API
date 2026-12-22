package app

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"haas/internal/platform/config"
)

func TestDefaultDeploymentIdentity(t *testing.T) {
	owner := func(path string) string {
		cfg := &config.Config{DBURL: path}
		_, err := openStore(cfg, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		return cfg.DeploymentID
	}
	path := t.TempDir() + "/db"
	id := owner(path)
	if id == "" || owner(path) != id || owner(t.TempDir()+"/other") == id {
		t.Fatal("default deployment identity should belong to one database across restarts")
	}
}

func TestOpenStoreDoesNotLeakDatabasePassword(t *testing.T) {
	// Nothing listens on port 1, so valid URLs fail when they connect.
	for name, url := range map[string]string{
		"userinfo":        "postgres://haas:s3cret@127.0.0.1:1/app?sslmode=disable",
		"query parameter": "postgresql://127.0.0.1:1/app?user=haas&password=s3cret&sslmode=disable",
		"invalid port":    "postgres://haas:s3cret@127.0.0.1:port/app",
		"invalid escape":  "postgres://haas:s3cret%zz@127.0.0.1:1/app",
		"invalid option":  "postgres://127.0.0.1:1/app?password=s3cret&sslmode=nonsense",
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			_, err := openStore(&config.Config{DBURL: url}, slog.New(slog.NewTextHandler(&logs, nil)))
			if err == nil {
				t.Fatal("expected an error")
			}
			if out := logs.String() + err.Error(); strings.Contains(out, "s3cret") {
				t.Fatalf("password leaked: %s", out)
			}
			if !strings.HasPrefix(name, "invalid") && !strings.Contains(logs.String(), "host=127.0.0.1 database=app") {
				t.Fatalf("connection target missing from log: %s", logs.String())
			}
		})
	}
}
