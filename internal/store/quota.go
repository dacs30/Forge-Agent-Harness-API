package store

import (
	"errors"
	"fmt"
	"math"

	"haas/internal/domain"
)

var ErrQuotaExceeded = errors.New("tenant quota exceeded")

// Every persisted environment reserves capacity until cleanup deletes it.
type TenantUsage struct{ Environments, NanoCPU, MemoryMB int64 }

func (u TenantUsage) Check(q domain.TenantQuota, spec domain.EnvironmentSpec) error {
	if q.Environments > 0 && u.Environments >= q.Environments {
		return fmt.Errorf("%w for environments: used=%d requested=1 limit=%d; destroy unused environments and retry after cleanup", ErrQuotaExceeded, u.Environments, q.Environments)
	}
	// Use the engine's NanoCPU units, avoiding floating point accumulation at exact limits.
	if q.CPU > 0 && float64(u.NanoCPU+int64(spec.CPU*1e9)) > math.Round(q.CPU*1e9) {
		return fmt.Errorf("%w for cpu: used=%g requested=%g limit=%g; reduce CPU or free capacity", ErrQuotaExceeded, float64(u.NanoCPU)/1e9, spec.CPU, q.CPU)
	}
	if q.MemoryMB > 0 && spec.MemoryMB > q.MemoryMB-u.MemoryMB {
		return fmt.Errorf("%w for memory_mb: used=%d requested=%d limit=%d; reduce memory or free capacity", ErrQuotaExceeded, u.MemoryMB, spec.MemoryMB, q.MemoryMB)
	}
	return nil
}
