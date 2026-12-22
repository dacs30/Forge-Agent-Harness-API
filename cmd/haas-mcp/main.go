package main

import (
	"log/slog"
	"os"
	"strings"

	"haas/internal/adapters/mcpserver"
)

func parseMCPKeys(raw, fallback string) []string {
	if raw == "" {
		return []string{fallback}
	}
	var keys []string
	for _, k := range strings.Split(raw, ",") {
		if t := strings.TrimSpace(k); t != "" {
			keys = append(keys, t)
		}
	}
	return keys
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	haasURL := os.Getenv("HAAS_URL")
	if haasURL == "" {
		haasURL = "http://localhost:8080"
	}

	apiKey := os.Getenv("HAAS_API_KEY")
	if apiKey == "" {
		logger.Error("HAAS_API_KEY is required but not set")
		os.Exit(1)
	}

	// MCP_API_KEYS: comma-separated keys clients must send as Bearer tokens to
	// authenticate with this MCP server. Defaults to HAAS_API_KEY.
	//
	// DESIGN CONSTRAINT — standalone single-tenant proxy:
	// All authenticated MCP requests are forwarded to the HaaS REST API using the
	// single HAAS_API_KEY, regardless of which MCP_API_KEY the client used.
	// Multiple MCP_API_KEYS provide access control to this proxy but do NOT create
	// separate HaaS tenants — all clients share the same REST identity.
	//
	// For true multi-tenant isolation (each API key = separate namespace), run the
	// embedded MCP server via `cmd/haas` instead, where MCP auth keys and REST keys
	// are the same set and each request is proxied with the caller's own key.
	mcpKeys := parseMCPKeys(os.Getenv("MCP_API_KEYS"), apiKey)

	transport := os.Getenv("MCP_TRANSPORT") // "stdio" (default) | "sse" | "http"
	s := mcpserver.New(haasURL, []string{apiKey})

	switch transport {
	case "sse":
		addr := os.Getenv("MCP_LISTEN_ADDR")
		if addr == "" {
			addr = ":8090"
		}
		publicURL := os.Getenv("MCP_PUBLIC_URL")
		logger.Info("starting haas MCP server (SSE)", "addr", addr, "public_url", publicURL, "haas_url", haasURL)
		if err := s.ServeSSE(addr, publicURL, mcpKeys); err != nil {
			logger.Error("MCP SSE server error", "error", err)
			os.Exit(1)
		}
	case "http":
		addr := os.Getenv("MCP_LISTEN_ADDR")
		if addr == "" {
			addr = ":8090"
		}
		logger.Info("starting haas MCP server (streamable HTTP)", "addr", addr, "haas_url", haasURL)
		if err := s.ServeStreamableHTTP(addr, mcpKeys); err != nil {
			logger.Error("MCP HTTP server error", "error", err)
			os.Exit(1)
		}
	default:
		logger.Info("starting haas MCP server (stdio)", "haas_url", haasURL)
		if err := s.ServeStdio(); err != nil {
			logger.Error("MCP stdio server error", "error", err)
			os.Exit(1)
		}
	}
}
