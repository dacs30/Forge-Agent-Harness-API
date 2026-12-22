# HaaS — Harness as a Service

**HaaS** is an environment harness service for AI agents. It provides a REST API and an MCP server to spin up isolated Docker containers on-demand, giving agents a full machine to work with — complete with shell access, file management, and automatic lifecycle cleanup.

The premise is simple: **AI agents work better when they have a real environment to operate in.** Instead of sandboxed snippets or simulated shells, HaaS gives each agent its own container with a real filesystem, real networking, and real command execution — then cleans it up when the agent is done.

Example usage:
![Test Chat App using HaaS](image.png)

---

## Architecture

### System Overview

```mermaid
graph TB
    Agent["🤖 AI Agent"]
    HaaS["HaaS API Server<br/>:8080"]
    MCP["MCP Server<br/>:8091"]
    Docker["Docker Daemon"]

    Agent -->|REST API| HaaS
    Agent -->|MCP / Streamable HTTP| MCP
    MCP -->|REST API| HaaS
    HaaS -->|Docker SDK| Docker

    subgraph Containers["Managed Containers"]
        C1["env_a1b2c3d4<br/>ubuntu:22.04"]
        C2["env_e5f6g7h8<br/>python:3.12"]
        C3["env_i9j0k1l2<br/>node:20"]
    end

    Docker --- C1
    Docker --- C2
    Docker --- C3

    Reaper["⏰ Reaper<br/>cleanup every 30s"]
    Reaper -->|stop expired| Docker
    Reaper -.->|check idle/lifetime| HaaS
```

### Internal Architecture

```mermaid
graph TD
    Main["cmd/haas/main.go<br/>Bootstrap & Graceful Shutdown"]

    Main --> API
    Main --> MCP
    Main --> Lifecycle
    Main --> Config
    Main --> Engine

    subgraph API["API Layer (internal/adapters/httpapi)"]
        Router["Router & Middleware"]
        EnvH["Environments Handler<br/>CRUD + tenant-admin"]
        ExecH["Exec Handler<br/>Streaming NDJSON"]
        FilesH["Files Handler<br/>List / Read / Write"]
        SnapH["Snapshots Handler<br/>Create / List / Restore / Delete"]
        Router --> EnvH
        Router --> ExecH
        Router --> FilesH
        Router --> SnapH
    end

    subgraph MCP["MCP Server (internal/adapters/mcpserver)"]
        MCPSrv["MCP Server<br/>Streamable HTTP"]
        Tools["Tool Handlers<br/>27 haas_* tools"]
        Resources["Resource Handlers<br/>haas://environments"]
        MCPClient["HaaS HTTP Client"]
        MCPSrv --> Tools
        MCPSrv --> Resources
        Tools --> MCPClient
        Resources --> MCPClient
    end

    subgraph Lifecycle["Lifecycle (internal/lifecycle)"]
        Reaper["Reaper<br/>Background cleanup"]
    end

    subgraph Engine["Engine (internal/engine, internal/adapters/docker)"]
        EngineI["Engine Interface"]
        DockerE["DockerEngine"]
        MockE["MockEngine"]
        EngineI --> DockerE
        EngineI --> MockE
    end

    subgraph Store["Store (internal/store, internal/adapters/storage)"]
        StoreI["Store Interface"]
        MemStore["MemoryStore"]
        StoreI --> MemStore
    end

    Config["Config<br/>env vars"]

    EnvH --> StoreI
    EnvH --> EngineI
    ExecH --> StoreI
    ExecH --> EngineI
    FilesH --> StoreI
    FilesH --> EngineI
    Reaper --> StoreI
    Reaper --> EngineI
    DockerE --> DockerD["Docker Daemon"]
    MCPClient --> Router
```

### Container Lifecycle

```mermaid
stateDiagram-v2
    [*] --> creating : POST /v1/environments
    creating --> running : Container started
    running --> stopping : DELETE or Reaper
    stopping --> destroyed : Container removed
    destroyed --> [*]

    note left of running
        exec / file ops reset idle timer
        Idle timeout: 10 min (default)
        Max lifetime: 60 min (default)
    end note
```

### Exec Streaming

```mermaid
sequenceDiagram
    participant Agent
    participant HaaS
    participant Container

    Agent->>HaaS: POST /v1/environments/{id}/exec<br/>{"command": ["bash", "-c", "ls -la"]}
    HaaS->>Container: Docker exec create + attach

    loop NDJSON stream
        Container-->>HaaS: stdout/stderr chunks
        HaaS-->>Agent: {"stream":"stdout","data":"..."}
    end

    Container-->>HaaS: Process exits
    HaaS-->>Agent: {"stream":"exit","data":"0"}
```

---

## Quick Start

### Prerequisites

- **Go 1.22+**
- **Docker** running locally

### Build & Run

```bash
# Build REST server
make build

# Build MCP standalone binary
make build-mcp

# Run (starts both REST API on :8080 and MCP server on :8091)
make run
```

### Authentication

HaaS requires an API key before starting. Add it to a `.env` file in the project root:

```bash
HAAS_API_KEYS=your-secret-key
```

Multiple keys are supported (comma-separated):

```bash
HAAS_API_KEYS=key-for-agent-1,key-for-agent-2
```

The same keys are used to authenticate both the REST API and the MCP server.

### Verify

```bash
# REST API
curl http://localhost:8080/healthz
# {"status":"ok"}

# MCP server
curl -X POST http://localhost:8091/ \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer your-secret-key" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}'
```

---

## Connecting Agents

HaaS supports two integration paths. Clients can use either or both.

### Option 1 — REST API

Direct HTTP calls. Use this when you control the backend and want to implement your own tool execution loop with the Anthropic SDK.

All requests to `/v1/environments` require a Bearer token:

```bash
curl -H "Authorization: Bearer your-secret-key" http://localhost:8080/v1/environments
```

See the [API Reference](#api-reference) below.

### Option 2 — MCP Server

The MCP server starts automatically alongside the REST API on `:8091`. It exposes HaaS operations as MCP tools that AI models can call natively. [docs/parity.md](docs/parity.md) maps every REST operation to its MCP tool, Go client method and Go dispatcher tool, and explains the intentional gaps.

**Tools exposed:**

| Tool | Description |
|---|---|
| `haas_create_environment` | Spin up a new container |
| `haas_list_environments` | List active environments for the current user |
| `haas_get_environment` | Get environment details |
| `haas_destroy_environment` | Destroy an environment |
| `haas_exec` | Run a command, returns stdout/stderr/exit code |
| `haas_start_job` | Start a background job, returns a job ID |
| `haas_list_jobs` | List an environment's background jobs |
| `haas_get_job` | Get a job's state and exit code |
| `haas_get_job_logs` | Read a job's stdout or stderr by offset |
| `haas_cancel_job` | Cancel a job and all its processes |
| `haas_list_files` | List files at a path |
| `haas_read_file` | Read a file |
| `haas_write_file` | Write a file |
| `haas_register_skill` | Register (or replace) a skill in the current user's library from a map of file paths to text contents |
| `haas_list_skills` | List skills in the current user's library |
| `haas_get_skill` | Get a registered skill's metadata |
| `haas_delete_skill` | Delete a skill from the library |
| `haas_install_skill` | Install a skill directly into one running environment |
| `haas_list_installed_skills` | List Agent Skills installed in a container (name + description from SKILL.md) |
| `haas_create_snapshot` | Save the container filesystem as a snapshot |
| `haas_list_snapshots` | List saved snapshots for the current user |
| `haas_get_snapshot` | Get snapshot details |
| `haas_restore_snapshot` | Create a new environment from a snapshot |
| `haas_delete_snapshot` | Delete a snapshot |
| `haas_list_tenant_environments` | List all environments across every end-user (service-owner view) |
| `haas_list_tenant_snapshots` | List all snapshots across every end-user (service-owner view) |
| `haas_list_tenant_skills` | List all registered skills across every end-user (service-owner view) |

All tools except `haas_list_tenant_*` accept an optional `user_id` parameter. When set, the operation is scoped to that end-user within the tenant (see [Multi-tenancy](#multi-tenancy) below).

**Resources exposed:**

| URI | Description |
|---|---|
| `haas://environments` | Live list of all active environments |
| `haas://environments/{id}` | Details of a specific environment |

#### Connect via VS Code

Add to `.vscode/mcp.json`:

```json
{
  "servers": {
    "Haas": {
      "url": "http://localhost:8091",
      "type": "http",
      "headers": {
        "Authorization": "Bearer your-secret-key"
      }
    }
  }
}
```

#### Connect via Claude Desktop (stdio)

Build the standalone binary and configure Claude Desktop:

```bash
make build-mcp
```

Add to `~/Library/Application Support/Claude/claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "haas": {
      "command": "/absolute/path/to/haas/bin/haas-mcp",
      "env": {
        "HAAS_URL": "http://localhost:8080",
        "HAAS_API_KEY": "your-secret-key"
      }
    }
  }
}
```

#### Connect via Anthropic SDK (remote/ngrok)

Expose the MCP server publicly (e.g. via ngrok), then pass it directly to the Anthropic SDK:

```bash
# Terminal 1
ngrok http 8091

# Terminal 2 — start HaaS
make run
```

```typescript
const response = await anthropic.beta.messages.create({
  model: "claude-sonnet-4-6",
  max_tokens: 8096,
  tools: [{
    type: "mcp",
    server_label: "haas",
    server_url: "https://your-ngrok-url",
  }],
  messages: [{ role: "user", content: userMessage }],
  betas: ["mcp-client-2025-04-04"],
});
```

---

## Multi-tenancy

HaaS supports two-level multi-tenancy out of the box.

**Tenant** — the owner of an API key (e.g. a SaaS product using HaaS). All requests authenticated with the same key belong to the same tenant namespace.

**End-user** — an individual user within a tenant (e.g. one of that product's customers). Pass `X-Haas-User-ID` on any request to scope it to a specific end-user. Their containers and snapshots are invisible to other end-users even under the same API key.

```bash
# Alice creates an environment — only she can see or use it
curl -X POST http://localhost:8080/v1/environments \
  -H "Authorization: Bearer your-secret-key" \
  -H "X-Haas-User-ID: alice" \
  -H "Content-Type: application/json" \
  -d '{"image": "ubuntu:22.04"}'

# Bob cannot see Alice's environment — GET returns 404
curl -H "Authorization: Bearer your-secret-key" \
     -H "X-Haas-User-ID: bob" \
     http://localhost:8080/v1/environments/env_alice123
```

Without `X-Haas-User-ID`, requests run as the service owner and can see all environments (equivalent to the tenant-admin view).

**Tenant-admin endpoints** return resources across all end-users under the API key:

```bash
# See every container created by any end-user under your key
curl -H "Authorization: Bearer your-secret-key" \
     http://localhost:8080/v1/tenant/environments
```

**Go SDK** — use `ForUser` to get a scoped client:

```go
client := sdk.New("http://localhost:8080", "your-secret-key")

aliceClient := client.ForUser("alice")
env, _ := aliceClient.CreateEnvironment(ctx, req) // scoped to alice

bobClient := client.ForUser("bob")
```

**MCP** — pass `user_id` to any tool to scope it to an end-user:

```json
{"tool": "haas_create_environment", "arguments": {"image": "ubuntu:22.04", "user_id": "alice"}}
```

---

## API Reference

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/healthz` | Health check (no auth required) |
| `POST` | `/v1/environments` | Create a new environment |
| `GET` | `/v1/environments` | List environments for the current user |
| `GET` | `/v1/environments/{id}` | Get environment details |
| `DELETE` | `/v1/environments/{id}` | Destroy an environment |
| `POST` | `/v1/environments/{id}/exec` | Execute a command (NDJSON stream) |
| `GET` | `/v1/environments/{id}/exec/ws` | Interactive terminal session (WebSocket) |
| `POST` | `/v1/environments/{id}/jobs` | Start a background job |
| `GET` | `/v1/environments/{id}/jobs` | List background jobs |
| `GET` | `/v1/environments/{id}/jobs/{job_id}` | Get a job's state and exit code |
| `GET` | `/v1/environments/{id}/jobs/{job_id}/logs?stream=&offset=&limit=` | Read a job's output |
| `POST` | `/v1/environments/{id}/jobs/{job_id}/cancel` | Cancel a job |
| `GET` | `/v1/environments/{id}/files?path=` | List files at path |
| `GET` | `/v1/environments/{id}/files/content?path=` | Download a file |
| `PUT` | `/v1/environments/{id}/files/content?path=` | Upload a file |
| `POST` | `/v1/environments/{id}/snapshots` | Create a snapshot from a running environment |
| `POST` | `/v1/environments/{id}/skills?name=` | Install a skill archive directly into a running environment |
| `GET` | `/v1/environments/{id}/skills` | List skills installed in a running environment (name + description from SKILL.md) |
| `GET` | `/v1/snapshots` | List snapshots for the current user |
| `GET` | `/v1/snapshots/{id}` | Get snapshot details |
| `DELETE` | `/v1/snapshots/{id}` | Delete a snapshot |
| `POST` | `/v1/skills?name=` | Register (or replace) a skill in the current user's library |
| `GET` | `/v1/skills` | List skills for the current user |
| `GET` | `/v1/skills/{id}` | Get skill details |
| `DELETE` | `/v1/skills/{id}` | Delete a skill from the library |
| `GET` | `/v1/tenant/environments` | List all environments across every end-user (tenant-admin) |
| `GET` | `/v1/tenant/snapshots` | List all snapshots across every end-user (tenant-admin) |
| `GET` | `/v1/tenant/skills` | List all skills across every end-user (tenant-admin) |

### Create an Environment

```bash
curl -X POST http://localhost:8080/v1/environments \
  -H "Authorization: Bearer your-secret-key" \
  -H "Content-Type: application/json" \
  -d '{
    "image": "ubuntu:22.04",
    "cpu": 1.0,
    "memory_mb": 2048,
    "network_policy": "full"
  }'
```

Response:
```json
{
  "id": "env_a1b2c3d4",
  "status": "running",
  "image": "ubuntu:22.04"
}
```

### Execute a Command

```bash
curl -X POST http://localhost:8080/v1/environments/env_a1b2c3d4/exec \
  -H "Authorization: Bearer your-secret-key" \
  -H "Content-Type: application/json" \
  -d '{"command": ["bash", "-c", "echo hello world"], "timeout_seconds": 30}'
```

Response (NDJSON stream):
```
{"stream":"stdout","data":"hello world\n"}
{"stream":"exit","data":"0"}
```

### Background Jobs

For commands that outlive a request. Jobs survive disconnects and server restarts, but not their environment.

```bash
curl -X POST http://localhost:8080/v1/environments/env_a1b2c3d4/jobs \
  -H "Authorization: Bearer your-secret-key" \
  -H "Content-Type: application/json" \
  -d '{"command": ["sh", "-c", "make test 2>&1"], "timeout_seconds": 1800}'
# {"id":"job_0123456789abcdef","state":"running",...}

curl -H "Authorization: Bearer your-secret-key" \
  "http://localhost:8080/v1/environments/env_a1b2c3d4/jobs/job_0123456789abcdef/logs?offset=0"
```

See [background jobs](docs/jobs.md) for states, cancellation, log retention and limits. Build with `make build`, which embeds the job supervisor; a server built with plain `go build` cannot start jobs or read files from containers.

### Interactive Terminal (WebSocket)

Connect to `GET /v1/environments/{id}/exec/ws` to open a live, bidirectional terminal session. The connection is a standard WebSocket (`ws://` or `wss://`).

**Query parameters:**

| Parameter | Default | Description |
|---|---|---|
| `cmd` | `bash` | Command to run (repeatable for arguments, e.g. `?cmd=python3&cmd=script.py`) |
| `working_dir` | (container default) | Working directory inside the container |

**Client → Server messages:**

```json
{"type": "input",  "data": "ls -la\n"}
{"type": "resize", "cols": 120, "rows": 40}
```

**Server → Client messages:**

```json
{"stream": "output", "data": "total 0\n..."}
{"stream": "exit",   "data": "0"}
{"stream": "error",  "data": "failed to start session"}
```

> TTY mode merges stdout and stderr into a single `output` stream.

**Example using [websocat](https://github.com/vi/websocat):**

```bash
websocat "ws://localhost:8080/v1/environments/env_a1b2c3d4/exec/ws?cmd=bash" \
  -H "Authorization: Bearer your-secret-key"
```

---

## Skills

Skills let consumers give their agents reusable capabilities. A **skill** is a directory containing a top-level `SKILL.md` (plus any supporting scripts/assets), packaged as a `tar.gz` and uploaded to HaaS. HaaS installs skills into each container at `HAAS_SKILLS_DIR` (default `/root/.claude/skills/<name>/`) so agents discover them automatically.

There are two ways to deliver a skill:

- **Tenant/user library (auto-injected)** — register a skill once; HaaS stores it and copies all of a user's skills into every new container that user creates, unless the create request [selects specific skills](#choose-which-skills-to-install). Survives container reaping.
- **Per-environment** — push a skill straight into one running container, without registering it in the library. Useful for one-off or task-specific skills.

Skills are scoped per end-user using the same `X-Haas-User-ID` model as environments and snapshots (see [Multi-tenancy](#multi-tenancy)).

**Archive requirements:** gzip-compressed tar with a top-level `SKILL.md`. Entries that escape the skill directory (path traversal) or use symlinks are rejected. Size is bounded by `HAAS_MAX_SKILL_MB` (and a decompression-ratio guard).

### Register a skill (library)

```bash
# Package the skill directory (SKILL.md must be at the archive root)
tar -czf my-skill.tar.gz -C ./my-skill .

# Register it under the name "my-skill" for end-user "alice"
curl -X POST "http://localhost:8080/v1/skills?name=my-skill" \
  -H "Authorization: Bearer your-secret-key" \
  -H "X-Haas-User-ID: alice" \
  -H "Content-Type: application/octet-stream" \
  --data-binary @my-skill.tar.gz
```

Response:
```json
{
  "id": "skill_a1b2c3d4e5f6",
  "name": "my-skill",
  "size_bytes": 2048,
  "created_at": "2026-06-21T10:00:00Z",
  "updated_at": "2026-06-21T10:00:00Z"
}
```

Registering again with the same `name` replaces the existing skill (the ID is preserved). Every environment Alice creates afterward will have the skill installed at `/root/.claude/skills/my-skill/`, unless the create request selects otherwise.

### Choose which skills to install

`POST /v1/environments` accepts an optional `skills` list of registered skill names. It works the same way when restoring from a `snapshot_id`, and on the `haas_create_environment` and `haas_restore_snapshot` tools.

| `skills` | Installed |
|---|---|
| omitted or `null` | every skill registered for the user (default) |
| `[]` | none |
| `["pdf", "csv"]` | exactly those; duplicates are ignored |

```bash
curl -X POST http://localhost:8080/v1/environments \
  -H "Authorization: Bearer your-secret-key" \
  -H "X-Haas-User-ID: alice" \
  -H "Content-Type: application/json" \
  -d '{"image": "ubuntu:22.04", "skills": ["pdf", "csv"]}'
```

A name that is not in the user's library is rejected with `400` before a container is created or quota is used. A skill that fails to install does not fail creation; it is reported in `skill_failures`, which is omitted when everything installed:

```json
{
  "id": "env_a1b2c3d4",
  "status": "running",
  "image": "ubuntu:22.04",
  "skill_failures": [
    { "name": "csv", "reason": "failed to install skill into container" }
  ]
}
```

If the library cannot be listed in the default mode, there is a single entry with a `reason` and no `name`. With an explicit selection, the same problem fails the request with `500`.

`skills` only controls what is added at creation. A snapshot keeps any skills already in its filesystem, even with `"skills": []`.

### Install a skill into one running environment

```bash
curl -X POST "http://localhost:8080/v1/environments/env_a1b2c3d4/skills?name=adhoc" \
  -H "Authorization: Bearer your-secret-key" \
  -H "Content-Type: application/octet-stream" \
  --data-binary @my-skill.tar.gz
# 204 No Content
```

### Uploading skills from an agent

The `haas_register_skill` and `haas_install_skill` tools (MCP and `sdk.Tools()`) take file contents as JSON instead of an archive, and pack the `tar.gz` themselves:

```json
{
  "name": "my-skill",
  "files": {
    "SKILL.md": "---\nname: my-skill\ndescription: Greets people\n---\nRun scripts/greet.sh",
    "scripts/greet.sh": "#!/bin/sh\necho hello"
  }
}
```

A top-level `SKILL.md` is required, paths are relative to the skill, and contents are text, with at most 256 files and 5 MiB in total. Files starting with `#!` are made executable. Nothing is read from the machine running the MCP server or SDK. For binary assets or larger skills, upload an archive over REST or with `RegisterSkill`.

### Discovering installed skills

How an agent *uses* a skill depends on what runtime is driving the container:

- **Agent runs inside the container** (e.g. Claude Code or the Claude Agent SDK launched via `haas_exec`) — it discovers `~/.claude/skills/` automatically. No extra wiring; the default `HAAS_SKILLS_DIR` is the standard discovery path.
- **Agent runs outside, driving the container over REST/MCP** — nothing auto-loads the skills. The harness must discover them and inject their descriptions into its prompt. Use this endpoint:

```bash
curl "http://localhost:8080/v1/environments/env_a1b2c3d4/skills" \
  -H "Authorization: Bearer your-secret-key"
```

```json
[
  { "name": "my-skill", "description": "Convert and inspect PDF files", "path": "/root/.claude/skills/my-skill" }
]
```

It reads the container's skills directory and parses each `SKILL.md` frontmatter, returning the `name` and `description` for every installed skill (both auto-injected library skills and per-environment installs). Surface these to the model, then have it read the full `SKILL.md` (via the file API or `haas_read_file`) when it decides to use one. The MCP equivalent is `haas_list_installed_skills`.

### Go SDK

```go
client := sdk.New("http://localhost:8080", "your-secret-key")
alice := client.ForUser("alice")

f, _ := os.Open("my-skill.tar.gz")
defer f.Close()
skill, _ := alice.RegisterSkill(ctx, "my-skill", f)   // library
skills, _ := alice.ListSkills(ctx)
_ = alice.DeleteSkill(ctx, skill.ID)

// Install only selected skills (nil = all registered, []string{} = none):
env, _ := alice.CreateEnvironment(ctx, apitypes.CreateEnvironmentRequest{
    Image:  "ubuntu:22.04",
    Skills: []string{"my-skill"},
})
for _, f := range env.SkillFailures {
    log.Printf("skill %s not installed: %s", f.Name, f.Reason)
}

// Or install directly into a single environment:
_ = alice.InstallSkillToEnvironment(ctx, "env_a1b2c3d4", "adhoc", f)

// Discover skills installed in a running container (name + description):
installed, _ := alice.ListInstalledSkills(ctx, "env_a1b2c3d4")
```

---

## Configuration

| Variable | Default | Description |
|---|---|---|
| `HAAS_API_KEYS` | (required) | Comma-separated list of valid API keys |
| `HAAS_LISTEN_ADDR` | `:8080` | REST API bind address |
| `DOCKER_HOST` | (auto) | Docker daemon socket |
| `HAAS_DEFAULT_CPU` | `1.0` | Default CPU cores per container |
| `HAAS_DEFAULT_MEMORY_MB` | `2048` | Default memory (MB) |
| `HAAS_DEFAULT_DISK_MB` | `4096` | Default disk (MB) |
| `HAAS_IDLE_TIMEOUT` | `10m` | Idle time before reaping |
| `HAAS_MAX_LIFETIME` | `60m` | Maximum container lifetime |
| `HAAS_DEFAULT_NETWORK_POLICY` | `none` | Default network policy |
| `HAAS_MAX_FILE_UPLOAD_MB` | `100` | Max file upload size (MB) |
| `HAAS_MAX_FILE_DOWNLOAD_MB` | `1024` | Max size of a file read from a container (MB) |
| `HAAS_MAX_SKILL_MB` | `50` | Max skill archive (tar.gz) upload size (MB) |
| `HAAS_SKILLS_DIR` | `/root/.claude/skills` | Directory inside the container where skills are installed |
| `HAAS_JOB_MAX_CONCURRENT` | `4` | Unfinished background jobs per environment |
| `HAAS_JOB_RETENTION` | `20` | Finished jobs kept per environment |
| `HAAS_JOB_LOG_MAX_MB` | `4` | Retained log per stream, per job (MB) |
| `HAAS_JOB_CANCEL_GRACE` | `10s` | Time between SIGTERM and SIGKILL when stopping a job |
| `HAAS_ALLOWED_IMAGES` | (all allowed) | Comma-separated allowlist of permitted Docker images (e.g. `ubuntu:22.04,python:3.12`) |
| `HAAS_DB_URL` | (in-memory) | Database URL for persistent storage. `sqlite:///path/to/haas.db` for local dev, `postgres://user:pass@host/db` for production |
| `HAAS_MCP_LISTEN_ADDR` | `:8091` | MCP server bind address |
| `HAAS_MCP_REST_URL` | (derived) | URL the MCP server uses to call the REST API — override for containerised deployments |

---

## Security

Every container is hardened:

- **No privileged mode** — containers run unprivileged
- **All capabilities dropped** — only `NET_BIND_SERVICE` added when networking is enabled
- **`no-new-privileges`** — prevents privilege escalation
- **PID limit: 256** — prevents fork bombs
- **Memory hard limit** — no swap, enforced ceiling
- **CPU limit** — capped cores via NanoCPUs
- **Network isolation** — `none` or `full`

The MCP server requires the same Bearer token as the REST API. Requests without a valid `Authorization: Bearer <key>` header are rejected with 401.

---

## Operations

Before upgrading, review [deployment ownership and legacy container migration](docs/lifecycle.md). Run one server per database. [Tenant quotas](docs/quotas.md) and [OpenTelemetry export](docs/telemetry.md) are opt-in.

## Network Policies

| Policy | Behavior |
|--------|----------|
| `none` | Complete network isolation — no inbound or outbound |
| `egress-limited` | Unsupported: creation returns HTTP 400, including when configured as the default. Existing containers are not reconfigured. |
| `full` | Full bridge networking — unrestricted access |

---

## Development

```bash
make build             # Build REST server binary → bin/haas
make build-mcp         # Build standalone MCP binary → bin/haas-mcp
make run               # Run REST + MCP servers
make run-mcp           # Run standalone MCP binary (stdio)
make test              # Run unit tests
make test-integration  # Run integration tests (requires Docker)
make lint              # Run golangci-lint
make clean             # Remove build artifacts
make deps              # Tidy go modules
```

Pushes and pull requests run two CI jobs. To reproduce them locally:

```bash
make build build-mcp
go vet -tags=integration ./...
go test -race ./...
docker info
HAAS_REQUIRE_DOCKER=1 HAAS_DEFAULT_DISK_MB=0 make test-integration
```

CI requires a reachable Docker daemon instead of skipping tests. The integration job disables per-container disk sizing because hosted runners may not support storage quotas.

---

## Project Structure

```
haas/
├── cmd/
│   ├── haas/                 # REST API + embedded MCP server
│   ├── haas-mcp/             # Standalone MCP server (stdio / SSE / HTTP)
│   └── haas-job/             # Helper that runs inside containers (jobs, file reads)
├── internal/
│   ├── domain/               # Core types (Environment, Job, Skill, Snapshot)
│   ├── service/              # Use cases
│   ├── lifecycle/            # Expiry of idle containers, reconciliation at startup
│   ├── engine/, store/       # Interfaces that the adapters implement
│   ├── adapters/
│   │   ├── httpapi/          # REST and WebSocket handlers
│   │   ├── mcpserver/        # MCP tools, resources and transports
│   │   ├── docker/           # Container runtime
│   │   └── storage/          # memory/ and sqlstore/ (SQLite, PostgreSQL)
│   ├── platform/             # config, auth, telemetry
│   └── app/                  # Connects everything and runs the server
├── pkg/                      # Go SDK and public API types
└── test/                     # Integration tests and test utilities
```

---

## Roadmap

- [x] **Go SDK** — Client library in `pkg/sdk/` using the types already defined in `pkg/apitypes`
- [x] **Python SDK** — For Python-based agent frameworks (LangChain, CrewAI, etc.) — [`haas-py`](https://pypi.org/project/haas-py/)
- [ ] **TypeScript SDK** — For JS/TS agent frameworks
- [x] **MCP Server** — [Model Context Protocol](https://modelcontextprotocol.io/) server so agents can use HaaS tools natively
- [x] **Persistent storage** — Swap `MemoryStore` for a database-backed implementation
- [x] **Image allowlist** — Restrict which Docker images can be used
- [x] **Auth & API keys** — Bearer token authentication via `HAAS_API_KEYS`
- [ ] **Egress firewall** — Proper iptables rules for `egress-limited` network policy
- [x] **WebSocket exec** — Interactive terminal sessions over WebSocket
- [x] **Container snapshots** — Save and restore environment state
- [x] **Multi-tenancy** — End-user isolation via `X-Haas-User-ID`; tenant-admin view across all users
- [x] **Skills** — Upload reusable Agent Skills; auto-injected per user or installed per environment

---

## License

MIT License.

Made with ❤️ and Claude by Danilo.
