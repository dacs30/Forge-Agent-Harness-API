package docker

import (
	"github.com/docker/docker/api/types/container"

	"haas/internal/domain"
)

func networkMode(policy domain.NetworkPolicy) container.NetworkMode {
	switch policy {
	case domain.NetworkNone:
		return "none"

	case domain.NetworkFull:
		return "bridge"
	default:
		return "none"
	}
}
