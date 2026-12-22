.PHONY: build build-mcp supervisor run run-mcp test test-integration lint clean

BINARY=haas
BINARY_MCP=haas-mcp

# Static helper that runs background jobs inside containers; embedded in the server.
supervisor:
	for arch in amd64 arm64; do \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch go build -trimpath -ldflags='-s -w' \
			-o internal/adapters/docker/supervisor/assets/haas-job-linux-$$arch ./cmd/haas-job || exit 1; \
	done

build: supervisor
	go build -o bin/$(BINARY) ./cmd/haas

build-mcp:
	go build -o bin/$(BINARY_MCP) ./cmd/haas-mcp

run: supervisor
	go run ./cmd/haas

run-mcp:
	go run ./cmd/haas-mcp

test:
	go test ./internal/...

test-integration: supervisor
	go test -tags=integration -v ./test/integration/...

lint:
	golangci-lint run ./...

clean:
	rm -rf bin/

deps:
	go mod tidy

.DEFAULT_GOAL := build
