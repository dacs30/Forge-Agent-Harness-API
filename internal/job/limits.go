package job

import "time"

// Limits bounds background jobs per environment.
type Limits struct {
	MaxConcurrent int
	Retention     int   // finished jobs kept
	LogMaxMB      int64 // retained log per stream, per job
	CancelGrace   time.Duration
}

// WithDefaults replaces unset and invalid limits: jobs are never unbounded.
func (l Limits) WithDefaults() Limits {
	if l.MaxConcurrent <= 0 {
		l.MaxConcurrent = 4
	}
	if l.Retention <= 0 {
		l.Retention = 20
	}
	if l.LogMaxMB <= 0 || l.LogMaxMB > 1024 {
		l.LogMaxMB = 4
	}
	if l.CancelGrace <= 0 {
		l.CancelGrace = 10 * time.Second
	}
	return l
}
