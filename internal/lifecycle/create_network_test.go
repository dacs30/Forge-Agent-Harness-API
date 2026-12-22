package lifecycle

import (
	"errors"
	"testing"
	"time"

	"haas/internal/adapters/storage/memory"
	"haas/internal/testkit"
)

func TestRejectLimitedNetwork(t *testing.T) {
	for _, policy := range []string{"", "egress-limited"} {
		cfg := testConfig()
		cfg.DefaultNetworkPolicy = "egress-limited"
		mem := memory.New(time.Minute, time.Hour)
		svc := newService(mem, &testkit.Runtime{}, cfg)
		_, err := svc.Create(t.Context(), "tenant", "user", CreateRequest{Image: "alpine:latest", NetworkPolicy: policy})
		if !errors.Is(err, ErrInvalidNetwork) {
			t.Fatalf("policy %q: got %v, want ErrInvalidNetwork", policy, err)
		}
	}
}
