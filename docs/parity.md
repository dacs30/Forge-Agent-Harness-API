# API parity

HaaS exposes its operations on four surfaces. The REST API (`internal/adapters/httpapi/router.go`) is the source of truth.

- **MCP**: `haas_*` tools served by `internal/adapters/mcpserver`.
- **Go client**: methods on `sdk.Client` in `pkg/sdk`.
- **Agent dispatcher**: `sdk.Tools()` definitions executed by `Client.Dispatch`.

"none" marks an intentional gap; the letter refers to the reasons below the table.

| REST operation | MCP tool | Go client | Agent dispatcher |
|---|---|---|---|
| `GET /healthz` | none (a) | none (a) | none (a) |
| `POST /v1/environments` | `haas_create_environment`, `haas_restore_snapshot` | `CreateEnvironment`, `RestoreSnapshot` | `haas_create_environment`, `haas_restore_snapshot` |
| `GET /v1/environments` | `haas_list_environments` | `ListEnvironments` | `haas_list_environments` |
| `GET /v1/environments/{id}` | `haas_get_environment` | `GetEnvironment` | `haas_get_environment` |
| `DELETE /v1/environments/{id}` | `haas_destroy_environment` | `DestroyEnvironment` | `haas_destroy_environment` |
| `POST /v1/environments/{id}/exec` | `haas_exec` | `Exec`, `ExecStream` | `haas_exec` |
| `GET /v1/environments/{id}/exec/ws` | none (b) | none (b) | none (b) |
| `POST /v1/environments/{id}/jobs` | `haas_start_job` | `StartJob` | `haas_start_job` |
| `GET /v1/environments/{id}/jobs` | `haas_list_jobs` | `ListJobs` | `haas_list_jobs` |
| `GET /v1/environments/{id}/jobs/{jobID}` | `haas_get_job` | `GetJob` | `haas_get_job` |
| `GET /v1/environments/{id}/jobs/{jobID}/logs` | `haas_get_job_logs` | `GetJobLogs` | `haas_get_job_logs` |
| `POST /v1/environments/{id}/jobs/{jobID}/cancel` | `haas_cancel_job` | `CancelJob` | `haas_cancel_job` |
| `GET /v1/environments/{id}/files` | `haas_list_files` | `ListFiles` | `haas_list_files` |
| `GET /v1/environments/{id}/files/content` | `haas_read_file` | `ReadFile` | `haas_read_file` |
| `PUT /v1/environments/{id}/files/content` | `haas_write_file` | `WriteFile` | `haas_write_file` |
| `POST /v1/environments/{id}/snapshots` | `haas_create_snapshot` | `CreateSnapshot` | `haas_create_snapshot` |
| `POST /v1/environments/{id}/skills` | `haas_install_skill` | `InstallSkillToEnvironment` | `haas_install_skill` |
| `GET /v1/environments/{id}/skills` | `haas_list_installed_skills` | `ListInstalledSkills` | `haas_list_installed_skills` |
| `GET /v1/snapshots` | `haas_list_snapshots` | `ListSnapshots` | `haas_list_snapshots` |
| `GET /v1/snapshots/{id}` | `haas_get_snapshot` | `GetSnapshot` | `haas_get_snapshot` |
| `DELETE /v1/snapshots/{id}` | `haas_delete_snapshot` | `DeleteSnapshot` | `haas_delete_snapshot` |
| `POST /v1/skills` | `haas_register_skill` | `RegisterSkill` | `haas_register_skill` |
| `GET /v1/skills` | `haas_list_skills` | `ListSkills` | `haas_list_skills` |
| `GET /v1/skills/{id}` | `haas_get_skill` | `GetSkill` | `haas_get_skill` |
| `DELETE /v1/skills/{id}` | `haas_delete_skill` | `DeleteSkill` | `haas_delete_skill` |
| `GET /v1/tenant/environments` | `haas_list_tenant_environments` | `ListTenantEnvironments` | none (c) |
| `GET /v1/tenant/snapshots` | `haas_list_tenant_snapshots` | `ListTenantSnapshots` | none (c) |
| `GET /v1/tenant/skills` | `haas_list_tenant_skills` | `ListTenantSkills` | none (c) |

MCP also serves the resources `haas://environments` and `haas://environments/{id}`. They read as the service owner because resources have no `user_id` argument.

## Intentional gaps

**(a) Health check.** An unauthenticated probe for load balancers and orchestrators, not an action for an agent or a tenant.

**(b) Interactive WebSocket exec.** A tool call is one request and one result, so it cannot carry a live terminal; agents use `haas_exec`. The Go client offers `ExecStream` for live output. Interactive use needs a WebSocket library, and the SDK does not take on that dependency.

**(c) Tenant-admin lists in the dispatcher.** The tenant routes return every end-user's resources and ignore `X-Haas-User-ID`. A host that hands `client.ForUser("alice")` to Alice's agent expects its tools to stay within Alice's scope, and a tenant tool would break that. The dispatcher therefore rejects these names as unknown tools, on unscoped clients too, so that scoping a client later never leaves a wider tool behind. Trusted Go code can call the `ListTenant*` methods directly.

MCP does have these tools because its trust boundary differs: `user_id` is an argument chosen by the caller, so an MCP session already holds the whole tenant's authority. **Do not connect an end-user's agent directly to the MCP server**; put the dispatcher with a `ForUser` client in between.

## Argument differences

| Topic | Difference |
|---|---|
| End-user scope | REST uses the `X-Haas-User-ID` header, MCP an optional `user_id` on every tool except `haas_list_tenant_*`, and Go `ForUser`. Dispatcher tools have no scope argument: the host picks the scope, not the model. |
| Create from snapshot | REST, Go and the dispatcher accept `snapshot_id` when creating an environment. In MCP, `haas_create_environment` requires `image`; use `haas_restore_snapshot`. |
| `env_vars` | Supported on create and restore everywhere. MCP converts non-string values to strings; the dispatcher rejects them. |
| Exec and job `command` | REST and Go take an argument array. The dispatcher takes a shell string run with `sh -c`. MCP advertises a shell string and also accepts an array. |
| Exec timeout | The tools default `timeout_seconds` to 30. REST and Go apply no timeout unless one is set. |
| Exec output | REST and `ExecStream` stream events. The tools and `Exec` return the collected output. |
| Exec `capture_output` | Accepted by REST and Go but has no effect, so it is not offered by the tools. |
| Skill upload | REST and Go take a `tar.gz`. The tools take a `files` map, described below. |
| Required arguments | MCP and the job, skill and `haas_get_snapshot` dispatcher tools check required arguments and IDs before sending a request. Older dispatcher tools leave this to the server. |

## Skill upload from tools

`haas_register_skill` and `haas_install_skill` take a `name` and `files`, a map of relative path to text content. `sdk.PackSkill` turns the map into the archive REST expects, and MCP calls the same code.

- A top-level `SKILL.md` is required. Absolute paths, `..`, backslashes and conflicting paths are rejected.
- The limits are 256 files and 5 MiB of content in total. The server's `HAAS_MAX_SKILL_MB` still applies.
- Files starting with `#!` are made executable.
- Paths only name locations inside the skill. Nothing is read from the machine running the MCP server or SDK.
- Binary files are not supported; upload those as an archive over REST or with the Go client.

The server validates every archive again and remains authoritative.

A registered skill is installed into the user's later environments, so an agent that can call `haas_register_skill` can influence that user's future sessions. If that is unwanted, check tool names before calling `Dispatch`: removing a definition from the `Tools()` list does not disable it.

## Adding an operation

`internal/adapters/mcpserver/parity_test.go` compares the inventory with the live router, the registered tools, the exported client methods and this page. For a new route:

1. Add one line to `parityInventory`. Leave a column empty for an intentional gap and give the reason in the last column.
2. Add the matching row to the table above.
3. If a tool needs an argument the test does not know yet (such as a new kind of ID), add a sample to `sampleArgs`.

To share a tool between the dispatcher and MCP, define it in `pkg/sdk` and add its name to `sdkTools` in `internal/adapters/mcpserver/tools_sdk.go`.
