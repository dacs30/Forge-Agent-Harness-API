# Environment lifecycle

Run one HaaS server per database and deployment. Set `HAAS_DEPLOYMENT_ID` to a stable, unique value **before** creating environments to enable startup removal of orphan containers. Never share an ID across databases on a Docker host. An empty or whitespace-only value disables orphan removal: SQL stores keep a generated UUID in `haas_deployment` for tracked containers, while in-memory stores use a fresh UUID per process. In-memory records do not survive restart, so an explicit ID makes all prior containers of that deployment orphans.

Before serving requests or starting the reaper, HaaS inventories all containers, including stopped ones. A container must have `haas.managed=true`, matching `haas.deployment.id`, a nonempty `haas.environment.id`, and the corresponding `haas-<environment-id>` name. Removal rechecks ownership and the full Docker ID. Names alone and labels inherited by differently named snapshot copies do not suffice. Volumes are not pruned.

- Matching running environments retain their IDs, activity and lifetime. Missing containers leave stale rows that are removed.
- Interrupted creates are rolled back, even if Docker started the container before the database update: skill installation may not have completed. Pending removals and exited containers are cleaned up. Removal failure preserves the record for retry on restart.
- Inventory errors and conflicting ownership stop startup. Do not change deployment IDs with live environments. Before upgrading a legacy database, drain containers with the previous version or manually verify and retire legacy resources. HaaS will not adopt or remove containers lacking ownership labels.

REST commands hold a process-local idle exemption while attached, even without output. Completion, timeout or disconnect releases it and records last use without extending `expires_at`. Closing the stream does not guarantee Docker has terminated the command. Concurrent commands are counted independently. The reaper still enforces maximum lifetime on its normal sweep, and no exemption survives restart.

[Background jobs](jobs.md) are different: an unfinished job keeps its environment from being reaped as idle, including after a restart, until the maximum lifetime.
