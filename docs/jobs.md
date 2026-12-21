# Background jobs

A job is a command that runs in an environment independently of any HTTP request. It has an ID, a preserved exit status and bounded logs, and it survives client disconnects and HaaS server restarts.

| Method | Path | |
| --- | --- | --- |
| `POST` | `/v1/environments/{id}/jobs` | Start. Body: `command` (argv, no implicit shell), `working_dir`, `timeout_seconds` (0 = none). Returns 201. |
| `GET` | `/v1/environments/{id}/jobs` | List, newest first |
| `GET` | `/v1/environments/{id}/jobs/{job_id}` | Status |
| `GET` | `/v1/environments/{id}/jobs/{job_id}/logs` | Query: `stream=stdout\|stderr`, `offset`, `limit` |
| `POST` | `/v1/environments/{id}/jobs/{job_id}/cancel` | Request cancellation. Returns 202, or 200 if already finished. |

Every operation first resolves the environment for the calling user, so another user's environment or job is a 404. Commands are stored with the job and returned to its owner. They are never logged or put in telemetry.

## Decision

HaaS copies a small static Linux program, the **supervisor** (`cmd/haas-job`), into the container and starts it with a detached `docker exec`. One supervisor runs one job: it starts the command, writes bounded logs, enforces the timeout, handles cancellation and records the outcome in `/.haas/jobs/<job_id>/`.

Responsibility is split so that no single unreliable party decides the state:

| Fact | Source of truth |
| --- | --- |
| The job exists, its command, a cancel request, its **final** result | HaaS database |
| Whether the supervisor is alive, and its exit code | Docker (`exec inspect`), which the workload cannot edit |
| Why it ended, signal, times, log positions | Supervisor's status file, cross-checked against Docker |

The server keeps no job goroutines or in-memory state. Each read observes Docker and the status file, so a restart needs no recovery step. The first terminal result observed is written with a compare-and-set and never changes.

The server cancels by copying a `cancel` file into the container, which the supervisor polls. That works even when the job has used up the container's PID limit, where `docker exec` can fail. It reads status and logs by running the same program with a read subcommand, which returns a bounded number of bytes. Nothing needs tools from the image or passes text to a shell.

Files are deliberately **not** read with Docker's copy API (`CopyFromContainer`). Docker holds the container's lock until such a copy ends, and closing the client's connection does not reliably stop it. One huge sparse file would then block inspecting or removing the container, and removing any image. Checking the size first would leave a race.

### Rejected alternatives

- **Server holds an attached exec and buffers output.** Simplest, but a restart loses all output from then on, Docker forgets exit codes 5 to 10 minutes after an exec ends, and there is no way to kill the process.
- **Shell-script wrapper.** Needs `sh` and assorted tools with differing behaviour. It cannot reliably kill processes that call `setsid`, cannot rotate logs without loss or buffering, and forks, so it can fail at the PID limit.
- **A watcher in the server for each job.** Duplicates state that must be rebuilt after restart, and adds nothing to reading on demand.
- **Running each job in its own container.** Clean isolation, but it would not share the environment's processes, filesystem or resource limits.

The cost of the supervisor is a build step: `make build` cross-compiles it for amd64 and arm64 and embeds both. A server built with plain `go build` works, but starting a job returns 501.

**Image requirements:** none beyond those of the environment itself. No shell, libc or root user is needed. The daemon must be Linux on amd64 or arm64.

## States

```
starting ──► running ──► exited      command ended; exit_code is set (128+N and signal if killed by signal N)
    │           ├──────► cancelled   cancelled before the command ended
    │           ├──────► timed_out   timeout_seconds elapsed
    │           └──────► lost        outcome unknowable; see below
    └──────────────────► failed      the command never ran (not found, bad working_dir, ...)
```

- `cancelled` and `timed_out` include the exit code the command returned while being stopped, if it had started.
- The supervisor alone decides between a natural exit and a cancel, by which it saw first. A cancel accepted just as the command exits can therefore end as `exited`.
- A job is finished only when **all** its processes are gone. When the main command exits, leftover background processes are terminated too; use `exec` to start a daemon that should remain.
- **`lost`** means that the supervisor stopped without recording a consistent result: it was killed (for example `kill -9 -1`, or the OOM killer), its container stopped before the result was read, or its status was altered. No exit code is reported. The kernel kills the main command with the supervisor, but processes it had spawned may survive until the environment ends.
- A supervisor that is alive but whose status cannot be read is reported as `running`, without times or log sizes. This can happen at the PID limit, where log reads can also return 503 until processes end.
- If Docker cannot be reached, reads of unfinished jobs return 503 rather than a guess.

## Cancellation and timeout

Both send `SIGTERM` to every process of the job, wait `HAAS_JOB_CANCEL_GRACE`, then freeze and `SIGKILL` whatever remains. Cancelling is asynchronous and idempotent: poll the status until it is terminal. The request is stored first and delivered again on later reads, so it survives a failed delivery or a restart.

The supervisor is a *child subreaper*: descendants that daemonize or call `setsid` are re-parented to it and are still found. It finishes only when the kernel reports that it has no children left. It also reaps them, which matters because PID 1 in HaaS containers (`sleep`) does not, and zombies count against the 256 PID limit. Signals go through pidfds after checking the process start time, so a reused PID is not signalled.

Limits: a job runs as the same user as its supervisor, so hostile code can stop or kill the supervisor or delete the cancel file. Only destroying the environment is guaranteed to stop such code. Work that a job hands to a process outside itself, such as a daemon started by `exec`, is not part of the job.

## Logs

stdout and stderr are kept separately. Add `2>&1` in your own shell command to interleave them. Each stream is a rotating set of 8 segments, bounded as output is produced to `HAAS_JOB_LOG_MAX_MB`; the newest 7/8 or more is retained. The supervisor always drains the pipes, so a full log or full disk never blocks or kills a job.

`offset` is an absolute byte position in the stream since the job started. A response contains:

- `data` and `encoding`: `utf-8`, or `base64` if the bytes are not valid UTF-8. Characters are not split across reads.
- `offset`, `next_offset`: the range returned. Pass `next_offset` to continue. A read can return less than `limit` before the end.
- `skipped_bytes`: output between the requested and returned offset that rotation had discarded.
- `dropped_bytes`: output so far that could not be written, for example because the disk was full. It is not counted in offsets.
- `eof`: the job is finished and everything has been read.

## Environment lifetime

- An unfinished job keeps its environment from being reaped as idle, including after a restart. The reaper checks jobs before removing an idle environment, and leaves it alone if it cannot tell. The idle period restarts when HaaS observes that a job has finished.
- `HAAS_MAX_LIFETIME` always applies. A job cannot outlive its environment.
- When an environment expires or is destroyed, its jobs are killed and their records and logs are deleted with it. All job requests then return 404. Fetch results you need first.
- With the in-memory store, a server restart forgets environments and therefore jobs.
- A snapshot includes `/.haas`, and so retained job logs. Environments restored from it start with no jobs.

## Limits

| Variable | Default | |
| --- | --- | --- |
| `HAAS_JOB_MAX_CONCURRENT` | `4` | Unfinished jobs per environment. More return 429. |
| `HAAS_JOB_RETENTION` | `20` | Finished jobs kept per environment. Starting a job removes the oldest beyond this, with their logs. |
| `HAAS_JOB_LOG_MAX_MB` | `4` | Retained log per stream, per job |
| `HAAS_JOB_CANCEL_GRACE` | `10s` | Time between `SIGTERM` and `SIGKILL` |

Logs use the environment's disk: at most (concurrent + retention) × 2 × the log limit, 192 MB by default. Each supervisor uses about 5 MB of memory and ten of the 256 PIDs (threads count). A command is limited to 64 KiB in total. Limits are fixed when a job starts.

## Trust

Everything read from the container is treated as hostile. Reads are bounded inside the container and again by the server, do not follow links, and have a deadline. Status fields are validated, and failure messages come from a fixed list. A workload that tampers with `/.haas` can only affect jobs in its own environment. A forged result that disagrees with Docker's exit code is reported as `lost`. Docker drops that exit code after some minutes, so a job first read later than that relies on the status file alone.
