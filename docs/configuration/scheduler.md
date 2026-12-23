# Scheduling and timeouts

[Configuration reference](../../README.md#configuration-reference) · [Project settings](project.md) · [Tools](tools.md)

Use the top-level `scheduler` object to control how long Localdev keeps services for retries and how long asynchronous requests stay valid. **These settings do not set a test’s execution timeout or change queue ordering.** All workspaces using the same daemon share the policy.

## Duration fields

Every field is an optional JSON string. Omit a field or set it to `""` to use its default. Nonempty values must be positive Go durations. Examples include `"500ms"`, `"45s"`, `"1m30s"`, `"1.5h"` and `"24h"`. Numbers, `"60"` without a unit, `"0s"`, `"-1m"` and `"1d"` are invalid.

| Field | Default | When the clock starts | What happens at expiry |
| --- | --- | --- | --- |
| `idle` | `"15m"` | Last scheduled command completion when no other workspace is waiting for the session | Localdev releases the idle session’s services. It does not delete worktrees or volumes. |
| `success` | `"1m"` | Last successful scheduled completion, if another workspace is waiting | The owner’s retry window ends. Contested services can pass to the next request. |
| `failure` | `"3m"` | Last failed scheduled completion, if another workspace is waiting | The longer debugging window ends. `session_continue` also uses this window under contention. |
| `contended` | `"5m"` | Arrival of the first competing request during continuous contention | Caps the owner’s retry window. It never interrupts a running scheduled command. |
| `claim` | `"3m"` | An asynchronous `session_acquire` obtains newly reserved services and becomes `ready` | An unclaimed offer expires. Localdev releases the newly reserved services, not services already held before the request. |
| `abandon` | `"30m"` | Asynchronous submission, renewed by each poll by operation ID while still queued | Localdev drops a queued request that no longer receives polls. This does not time out running work. |

The `idle` and retry windows are alternatives, not cumulative. Under contention, the earlier of the retry deadline and the `contended` cap wins. If another workspace first requests the API more than a minute after your successful test ended, the default success window has already elapsed.

## Example: favor quick handoffs

Use this `scheduler` object alongside your existing repositories and tools. These durations shorten the time a second workspace waits for an idle service while still allowing two minutes to debug a failure.

```json
{
  "scheduler": {
    "idle": "10m",
    "success": "30s",
    "failure": "2m",
    "contended": "4m",
    "claim": "90s",
    "abandon": "20m"
  }
}
```

Suppose workspace A holds `api` and `web`. Workspace B needs only `api`.

| Time | Event | Result with the example settings |
| --- | --- | --- |
| 10:00:00 | A’s integration test fails. | With no waiter, the idle deadline is 10:10:00. |
| 10:00:20 | B requests the API. | A can retry until 10:02:00, measured from the failure. The contention cap is 10:04:20, measured from B’s arrival. |
| 10:01:50 | A retries using its held services. | B waits while the test runs. |
| 10:03:00 | A’s retry fails. | Two more minutes would end at 10:05:00. The cap shortens the hold to 10:04:20. |
| 10:04:20 | No command is active and B still needs the API. | The API is eligible for handoff. A keeps `web` under the idle policy. |

If the retry had succeeded at 10:03:00, the API would instead be eligible at 10:03:30. If the test were still running at 10:04:20, Localdev would wait for it to finish. These are eligibility times, not guaranteed startup times. Stopping the previous service and starting the next one also take time.

When the queue no longer contains a competing request, the contention cap clears. An agent can release early with `session_release` or a configured stop tool. `session_continue` resets the last-completion time and selects the failure window, but cannot move the cap while contention continues.

## Asynchronous requests

`async` is an MCP call argument, not a configuration field. Synchronous calls wait for the result. Cancelling a synchronous wait loses its queue position. For a long wait, the agent can submit a request asynchronously and receive an `operationId` immediately.

### Reserve first, keep editing

With `api` and `worker` configured, the agent can request both keys together. The following examples show MCP calls, not terminal commands. `ID` and `OP` represent the returned workspace and operation IDs.

```text
session_acquire({"workspace":"ID","services":["api","worker"],"async":true})
queue_status({"operationId":"OP"})
operation_status({"operationId":"OP"})
```

While the request is `queued`, `queue_status` reports the position among conflicting requests and the workspaces blocking it. Polling `queue_status` or `operation_status` with the ID renews `abandon`. Listing operations by workspace does not. Only queued operations can be withdrawn with `queue_cancel`.

If new reservations are granted, the operation becomes `ready`. The agent should call the configured start tools within `claim`. For example, if the offer becomes ready at 10:05:00 with the example settings, claim it before 10:06:30. Polling does **not** extend a ready offer. A reservation starts no process. A request for services already held can succeed without a new offer.

### Start and test when available

With the [host service example](tools.md#example-supervised-host-service), the agent can submit the test directly:

```text
api_check({"workspace":"ID","start":["api_start"],"async":true})
operation_status({"operationId":"OP"})
```

The daemon saves the job, obtains the required resources, starts the API and runs the check. There is no separate claim step for a queued start or test. The agent polls until it sees a terminal result, reads the output or error and releases the session after related retries.

Keep the test’s inputs unchanged while waiting. The daemon runs against the checkout as it exists at execution time, not a snapshot from submission. A workspace can have one scheduled request pending at a time. Ordinary nonexclusive commands, such as unit tests, can run while a request is queued, not while the workspace is busy executing it.

## Fixed behavior and recovery

- Localdev reserves the entire requested set before starting anything new. Unrelated requests can proceed. Conflicting requests wait in order, except for retries using only resources an owner already holds during its valid hold. An exclusive request or session conflicts with every other scheduled session.
- A handoff stops only contested services unless exclusivity requires the entire session. If stopping a service fails, check `workspace_status` for the session’s `Problem` instead of assuming the service is free.
- `workspace_status` shows recorded ownership, selected starts and queued requests. `workspace_status({"refresh":true})` also runs configured probes and reports live container state when Docker is configured. A failed probe does not release ownership.
- Disconnecting an MCP adapter does not cancel submitted asynchronous jobs. After a daemon restart, reattach to the workspace. Queued asynchronous requests can resume, subject to expiry. The daemon marks previously starting, running and unclaimed ready operations as `interrupted`. Check side effects before retrying. Localdev does not undo changes made by a command.
- Completed operation results remain available until workspace cleanup. The [tool execution limits](tools.md#command-directories) and service readiness timeouts are independent of these six scheduler fields.
