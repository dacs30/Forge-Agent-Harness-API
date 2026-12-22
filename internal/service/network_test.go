package service

import (
	"errors"
	"testing"
	"time"

	"haas/internal/adapters/storage/memory"
	"haas/internal/engine"
	"haas/internal/testkit"
)

func TestRejectLimitedNetwork(t *testing.T) {
	for _, policy := range []string{"", "egress-limited"} {
		cfg := testConfig()
		cfg.DefaultNetworkPolicy = "egress-limited"
		mem := memory.New(time.Minute, time.Hour)
		svc := NewEnvironmentService(mem, &engine.MockEngine{}, testkit.Logger(), cfg)
		_, err := svc.CreateEnvironment(t.Context(), "tenant", "user", CreateEnvironmentInput{Image: "alpine:latest", NetworkPolicy: policy})
		if !errors.Is(err, ErrInvalidNetwork) {
			t.Fatalf("policy %q: got %v, want ErrInvalidNetwork", policy, err)
		}
	}
}
