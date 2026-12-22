// Package environment defines environments: isolated containers that belong to a
// user, with bounded resources and lifetime.
package environment

import "time"

// NetworkPolicy is the network access of a container. NetworkEgressLimited is
// recognised in old records but cannot be requested.
type NetworkPolicy string

const (
	NetworkNone          NetworkPolicy = "none"
	NetworkEgressLimited NetworkPolicy = "egress-limited"
	NetworkFull          NetworkPolicy = "full"
)

func (n NetworkPolicy) Valid() bool {
	switch n {
	case NetworkNone, NetworkFull:
		return true
	}
	return false
}

type Status string

const (
	StatusCreating  Status = "creating"
	StatusRunning   Status = "running"
	StatusStopping  Status = "stopping"
	StatusStopped   Status = "stopped"
	StatusDestroyed Status = "destroyed"
)

type Spec struct {
	Image         string            `json:"image"`
	CPU           float64           `json:"cpu"`
	MemoryMB      int64             `json:"memory_mb"`
	DiskMB        int64             `json:"disk_mb"`
	NetworkPolicy NetworkPolicy     `json:"network_policy"`
	EnvVars       map[string]string `json:"env_vars"`
}

type Environment struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	UserID      string    `json:"user_id"`
	Spec        Spec      `json:"spec"`
	Status      Status    `json:"status"`
	ContainerID string    `json:"container_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	LastUsedAt  time.Time `json:"last_used_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}
