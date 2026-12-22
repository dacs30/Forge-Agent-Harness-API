// Package supervisor embeds the job supervisor binaries built by the Makefile.
package supervisor

import (
	"embed"
	"errors"
)

//go:embed assets
var assets embed.FS

var ErrUnavailable = errors.New("no container helper for this platform; build the server with make build and use a linux/amd64 or linux/arm64 Docker daemon")

// Binary returns the static supervisor executable for a Linux architecture.
func Binary(arch string) ([]byte, error) {
	if arch != "amd64" && arch != "arm64" {
		return nil, ErrUnavailable
	}
	b, err := assets.ReadFile("assets/haas-job-linux-" + arch)
	if err != nil || len(b) == 0 {
		return nil, ErrUnavailable
	}
	return b, nil
}
