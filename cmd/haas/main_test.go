package main

import (
	"haas/internal/config"
	"log/slog"
	"testing"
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
