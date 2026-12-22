package config

import (
	"os"
	"strconv"
	"strings"
	"time"

	"haas/internal/environment"
)

type Config struct {
	TenantQuota          environment.Quota
	DeploymentID         string
	ListenAddr           string
	DockerHost           string
	DefaultCPU           float64
	DefaultMemoryMB      int64
	DefaultDiskMB        int64
	IdleTimeout          time.Duration
	MaxLifetime          time.Duration
	DefaultNetworkPolicy string
	MaxFileUploadMB      int64
	MaxFileDownloadMB    int64  // largest file that can be read from a container
	MaxSkillMB           int64  // max size of an uploaded skill archive (tar.gz), in MB
	SkillsDir            string // directory inside the container where skills are installed
	APIKeys              []string
	AllowedImages        []string // empty = all images allowed
	DBURL                string   // empty = in-memory store; sqlite:///path or postgres://... for persistent

	// MCP server. Runs alongside the REST API.
	MCPListenAddr string // e.g. ":8091"
	MCPRESTURL    string // URL the MCP server uses to call the REST API (default: derived from ListenAddr)

	Jobs JobLimits
}

// JobLimits bounds background jobs per environment.
type JobLimits struct {
	MaxConcurrent int
	Retention     int   // finished jobs kept
	LogMaxMB      int64 // retained log per stream, per job
	CancelGrace   time.Duration
}

// WithDefaults replaces unset and invalid limits: jobs are never unbounded.
func (l JobLimits) WithDefaults() JobLimits {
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

func Load() *Config {
	return &Config{
		TenantQuota: environment.Quota{
			Environments: envOrDefaultInt("HAAS_TENANT_MAX_ENVIRONMENTS", 0),
			CPU:          envOrDefaultFloat("HAAS_TENANT_MAX_CPU", 0),
			MemoryMB:     envOrDefaultInt("HAAS_TENANT_MAX_MEMORY_MB", 0),
		},
		DeploymentID:         strings.TrimSpace(os.Getenv("HAAS_DEPLOYMENT_ID")),
		ListenAddr:           envOrDefault("HAAS_LISTEN_ADDR", ":8080"),
		DockerHost:           envOrDefault("DOCKER_HOST", ""),
		DefaultCPU:           envOrDefaultFloat("HAAS_DEFAULT_CPU", 1.0),
		DefaultMemoryMB:      envOrDefaultInt("HAAS_DEFAULT_MEMORY_MB", 2048),
		DefaultDiskMB:        envOrDefaultInt("HAAS_DEFAULT_DISK_MB", 4096),
		IdleTimeout:          envOrDefaultDuration("HAAS_IDLE_TIMEOUT", 10*time.Minute),
		MaxLifetime:          envOrDefaultDuration("HAAS_MAX_LIFETIME", 60*time.Minute),
		DefaultNetworkPolicy: envOrDefault("HAAS_DEFAULT_NETWORK_POLICY", "none"),
		MaxFileUploadMB:      envOrDefaultInt("HAAS_MAX_FILE_UPLOAD_MB", 100),
		MaxFileDownloadMB:    envOrDefaultInt("HAAS_MAX_FILE_DOWNLOAD_MB", 1024),
		MaxSkillMB:           envOrDefaultInt("HAAS_MAX_SKILL_MB", 50),
		SkillsDir:            envOrDefault("HAAS_SKILLS_DIR", "/root/.claude/skills"),
		APIKeys:              envOrDefaultStringSlice("HAAS_API_KEYS", nil),
		AllowedImages:        envOrDefaultStringSlice("HAAS_ALLOWED_IMAGES", nil),
		DBURL:                envOrDefault("HAAS_DB_URL", ""),
		MCPListenAddr:        envOrDefault("HAAS_MCP_LISTEN_ADDR", ":8091"),
		MCPRESTURL:           envOrDefault("HAAS_MCP_REST_URL", ""),
		Jobs: JobLimits{
			MaxConcurrent: int(envOrDefaultInt("HAAS_JOB_MAX_CONCURRENT", 0)),
			Retention:     int(envOrDefaultInt("HAAS_JOB_RETENTION", 0)),
			LogMaxMB:      envOrDefaultInt("HAAS_JOB_LOG_MAX_MB", 0),
			CancelGrace:   envOrDefaultDuration("HAAS_JOB_CANCEL_GRACE", 0),
		}.WithDefaults(),
	}
}

func envOrDefaultStringSlice(key string, fallback []string) []string {
	if v := os.Getenv(key); v != "" {
		parts := strings.Split(v, ",")
		keys := make([]string, 0, len(parts))
		for _, p := range parts {
			if t := strings.TrimSpace(p); t != "" {
				keys = append(keys, t)
			}
		}
		if len(keys) > 0 {
			return keys
		}
	}
	return fallback
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envOrDefaultFloat(key string, fallback float64) float64 {
	if v := os.Getenv(key); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return fallback
}

func envOrDefaultInt(key string, fallback int64) int64 {
	if v := os.Getenv(key); v != "" {
		if i, err := strconv.ParseInt(v, 10, 64); err == nil {
			return i
		}
	}
	return fallback
}

func envOrDefaultDuration(key string, fallback time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return fallback
}
