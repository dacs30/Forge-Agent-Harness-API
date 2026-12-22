package docker

import (
	"github.com/docker/docker/api/types/container"

	"haas/internal/environment"
)

func networkMode(policy environment.NetworkPolicy) container.NetworkMode {
	switch policy {
	case environment.NetworkNone:
		return "none"

	case environment.NetworkFull:
		return "bridge"
	default:
		return "none"
	}
}
