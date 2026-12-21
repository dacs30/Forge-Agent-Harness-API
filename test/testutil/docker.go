package testutil

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/docker/docker/client"
)

// SkipIfNoDocker skips the test if Docker is not available.
func SkipIfNoDocker(t *testing.T) {
	t.Helper()
	unavailable := t.Skipf
	if os.Getenv("HAAS_REQUIRE_DOCKER") == "1" {
		unavailable = t.Fatalf
	}
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		unavailable("docker client error: %v", err)
		return
	}
	defer cli.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := cli.Ping(ctx); err != nil {
		unavailable("docker not available: %v", err)
	}
}
