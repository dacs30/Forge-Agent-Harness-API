# Architecture

HaaS gives agents isolated containers ("environments") through a REST API and an
MCP server. This page explains where things are in the code and why. For using
HaaS, its endpoints and its settings, see the [README](README.md).

## Where to find things

Start with the feature you are interested in. Each one is a package that holds
its types, rules, errors and the interfaces it needs:

| Package | Answers |
|---|---|
| [`internal/environment`](internal/environment) | What is an environment? Who may see it, when is it in use, what counts against a quota? |
| [`internal/lifecycle`](internal/lifecycle) | How are environments created and removed? On request, on expiry and after a restart |
| [`internal/execution`](internal/execution) | How do commands and interactive terminals run while a client is connected? |
| [`internal/job`](internal/job) | How do commands run in the background? ([docs/jobs.md](docs/jobs.md)) |
| [`internal/file`](internal/file) | How are files listed, read and written? |
| [`internal/skill`](internal/skill) | How are Agent Skills stored and installed? |
| [`internal/snapshot`](internal/snapshot) | How is an environment saved and restored? |

The rest of the server connects these features to the outside world:

| Package | Purpose |
|---|---|
| `internal/adapters/httpapi` | REST and WebSocket API |
| `internal/adapters/mcpserver` | MCP tools; it calls the REST API over HTTP, so it has no rules of its own |
| `internal/adapters/docker` | Runs containers with Docker, including their isolation (`security.go`, `network.go`) |
| `internal/adapters/storage` | Keeps records: `memory`, or `sqlstore` for SQLite and PostgreSQL |
| `internal/platform` | Technical helpers without HaaS rules: `auth`, `config`, `telemetry`, `id`, `boundedio` |
| `internal/app` | Chooses the adapters, connects everything and runs the server |
| `internal/testkit` | Test doubles and helpers |
| `cmd/haas`, `cmd/haas-mcp` | The programs: REST and MCP server, standalone MCP server |
| `cmd/haas-job` | Small helper that runs inside containers, for jobs and file reads |
| `pkg/sdk`, `pkg/apitypes` | Public Go client |

## Dependencies

```mermaid
flowchart TD
    app["app"] --> adapters
    app --> lifecycle
    subgraph adapters["adapters"]
        direction LR
        httpapi
        mcpserver
        docker
        storage
    end
    adapters --> lifecycle
    subgraph features["features"]
        lifecycle --> skill & snapshot
        skill --> file
        execution & job & file & snapshot --> environment
    end
    adapters --> execution & job
```

- **Features do not know the outside world.** They never import an adapter, HTTP,
  SQL, Docker or the configuration. A feature declares what it needs as small
  interfaces, usually a `Repository` and a `Runtime`, and adapters implement them.
- **Features depend on each other in one direction,** as drawn above.
- **Adapters do not know each other.** Only `app` does.

[`internal/architecture_test.go`](internal/architecture_test.go) enforces this in
CI. If it fails, the usual fix is to declare an interface in the feature.

## Following a request

`POST /v1/environments/{id}/exec` runs a command:

1. `httpapi/middleware.go` assigns a request ID, recovers from panics and logs.
   `platform/auth` turns the API key and `X-Haas-User-ID` into a tenant and user.
2. `httpapi/exec.go` finds the environment, decodes the request and calls
   `execution.Service.Run`. It knows status codes and NDJSON, but no rules.
3. `execution/command.go` marks the environment as in use, applies the timeout,
   starts the command, passes on its output and reports the exit code.
4. `docker/engine.go` implements `execution.Runtime` and splits Docker's stream
   into stdout and stderr.

All other endpoints follow the same path: handler, feature, adapter.

## Life of an environment

```mermaid
stateDiagram-v2
    [*] --> creating : reserve quota, create container
    creating --> running : started, skills installed
    creating --> [*] : failed, rolled back
    running --> [*] : destroyed or expired
    creating --> stopping : container could not be removed
    running --> stopping : container could not be removed
    stopping --> [*] : reaper retries
```

- **Create** (`lifecycle/create.go`) checks the request before it reserves quota,
  and rolls back if a later step fails. A skill that cannot be installed is
  reported but does not fail the environment.
- **Remove** (`lifecycle/remove.go`) always removes the container before its
  record, because the record is what lets a later attempt find the container.
- **Expire** (`lifecycle/reaper.go`) runs every 30 seconds and removes
  environments that are idle or past their maximum lifetime. Commands, terminals
  and jobs keep an environment from being idle, but do not extend its maximum
  lifetime. `environment/activity.go` makes sure that no command or job starts
  while the reaper is removing its environment.
- **Reconcile** (`lifecycle/reconcile.go`) runs at startup, before requests are
  accepted, and makes records and containers agree again. If it is not certain
  that a container belongs to this deployment, the server does not start. See
  [docs/lifecycle.md](docs/lifecycle.md).

## Rules worth knowing

- **Ownership.** Every lookup takes the user ID. An environment of someone else
  looks the same as one that does not exist. An empty user ID skips the check and
  is only for the reaper and reconciliation.
- **Recording use.** Call `environment.Service.Touch`. `Repository.Update`
  replaces the whole record, so a stale copy would undo newer changes.
- **Privacy.** Commands and their output are never logged. Errors that can contain
  them are replaced, for example by `execution.ErrStart`.
- **Containers are untrusted.** They control their files, output and process
  names, so reads are bounded and whatever the helper reports is validated.
- **Isolation.** Containers run without capabilities and privileges, with limits
  on CPU, memory and processes. Networking is `none` or `full`; `full` adds the
  `NET_BIND_SERVICE` capability. `egress-limited` is rejected, because it cannot
  be enforced.

## Common changes

**Add an endpoint.** Write the rule in its feature, the handler in `httpapi` and
the route in `httpapi/router.go`. Then add an MCP tool or list the route as an
exception in [docs/parity.md](docs/parity.md); a test compares the two.

**Add something that Docker must do.** Extend the feature's `Runtime`, implement
it in `adapters/docker`, and add it to `testkit.Runtime`. Trace it in
`app/tracing.go` if its duration matters.

**Store something new.** Extend the feature's `Repository` and both stores. The
tests in `adapters/storage` run against each of them.

**Add a setting.** Read it in `platform/config` and pass the value to the feature
in `app/services.go`.

## Tests

| Command | Covers |
|---|---|
| `go test -race ./...` | Everything that works without Docker |
| `make test-integration` | The whole server with real containers |
