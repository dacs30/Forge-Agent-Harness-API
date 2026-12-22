// Package supervisor embeds the job supervisor binaries built by the Makefile.
package supervisor

import (
	"embed"

	"haas/internal/environment"
)

//go:embed assets
var assets embed.FS

// Binary returns the static supervisor executable for a Linux architecture.
func Binary(arch string) ([]byte, error) {
	if arch != "amd64" && arch != "arm64" {
		return nil, environment.ErrHelperUnavailable
	}
	b, err := assets.ReadFile("assets/haas-job-linux-" + arch)
	if err != nil || len(b) == 0 {
		return nil, environment.ErrHelperUnavailable
	}
	return b, nil
}
