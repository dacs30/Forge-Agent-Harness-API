# Operational telemetry

`cmd/haas` exports OpenTelemetry metrics and traces over OTLP/HTTP. Export is off by default. Set the base URL of a trusted collector **before starting the server**, for example:

```sh
export OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318
export OTEL_METRIC_EXPORT_INTERVAL=10000  # milliseconds; default 60000
```

Enable the collector's HTTP receiver and both pipelines. Use HTTPS outside a trusted local network. No public scrape endpoint is added. The service name is `haas`; traces are batched and normal shutdown allows up to ten seconds to flush. Unset the endpoint to disable both signals.

| Instrument | Meaning |
| --- | --- |
| `haas.provision.duration` | Histogram in seconds, `outcome=success` or `error`. From validated create through store, engine startup, skill injection and any rollback. Validation failures are excluded. |
| `haas.environments.active` | Gauge of records in `running` status across all tenants at collection time, not a Docker health check. Includes persisted records after restart. Use max, not sum, across replicas sharing a database. A failed read omits the sample. |
| `haas.executions` | One counter increment per attempted HTTP or WebSocket execution, after streaming finishes or startup fails. `outcome` is `success` (zero), `nonzero`, `unknown` (no exit ID), `timeout`, `canceled`, or `error` (startup, stream or exit inspection failure). Invalid requests and failed upgrades are excluded. |
| `haas.cleanup.failures` | Counter of failed environment removal attempts during delete, rollback or reaping, including failed expiration scans. Failed retries count again. |

[Background jobs](jobs.md) add spans (`service.job.start` and `engine.job.*`) but are not counted in `haas.executions`, because they finish outside any request.

To verify, create an environment, execute a command, and delete the environment. Look for the provisioning histogram, execution counter and gauge after the next interval. The cleanup counter appears on the first failure. Alert on increases in cleanup failures and track the provisioning p95 by outcome.

Match the REST response `X-Trace-ID` or request log `trace_id` to the `api.request` span. Provisioning, execution and cleanup operations have nested service and engine spans. WebSocket exit inspection retains the trace after session cancellation. Background `lifecycle.reap` cycles have independent traces. Request IDs and trace IDs are never metric dimensions. Spans use route templates, status codes and bounded outcomes, not raw URLs, command arguments, working directories, output, error text, tenant/user labels or resource IDs. Configure upstream access logs to omit query strings too: WebSocket clients may supply commands in `cmd`.
