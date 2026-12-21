package service

import (
	"errors"
	"testing"
	"time"

	"haas/internal/engine"
	"haas/internal/store"
)

func TestRejectLimitedNetwork(t *testing.T) {
	for _, policy := range []string{"", "egress-limited"} {
		cfg := testConfig()
		cfg.DefaultNetworkPolicy = "egress-limited"
		mem := store.NewMemoryStore(time.Minute, time.Hour)
		svc := NewEnvironmentService(mem, &engine.MockEngine{}, testLogger(), cfg)
		_, err := svc.CreateEnvironment(t.Context(), "tenant", "user", CreateEnvironmentInput{Image: "alpine:latest", NetworkPolicy: policy})
		if !errors.Is(err, ErrInvalidNetwork) {
			t.Fatalf("policy %q: got %v, want ErrInvalidNetwork", policy, err)
		}
	}
}
