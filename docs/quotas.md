# Tenant resource quotas

Set these variables on the HaaS server and restart. Each tenant gets its own budget, shared by all of its end users. All three limits default to `0` (unlimited) and can be enabled independently.

```sh
HAAS_TENANT_MAX_ENVIRONMENTS=8
HAAS_TENANT_MAX_CPU=6.5
HAAS_TENANT_MAX_MEMORY_MB=16384
```

Counts and memory in MB are integers; CPU accepts fractional cores. Limits apply to the sum of requested resources after defaults, not measured utilization. Per-environment validation still applies. Lowering a limit does not evict existing environments.

Creates and snapshot restores reserve all three resources together before container creation. Creating, running, expired and cleanup-pending records all count until removed. Failed removal retains capacity until a successful destroy or reaper retry. SQL uses persisted environment records across restarts; memory budgets are local to a single server. Run one server per database as described in [lifecycle](lifecycle.md).

Over-budget requests return HTTP 429 before the engine is called. Example:

```json
{"code":429,"error":"tenant quota exceeded for memory_mb: used=15360 requested=2048 limit=16384; reduce memory or free capacity"}
```

Request fewer resources, destroy unused environments and wait for cleanup, or ask the operator to raise the indicated limit.
