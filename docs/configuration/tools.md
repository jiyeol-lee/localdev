# Tools and services

[Configuration reference](../../README.md#configuration-reference) · [Repositories](repositories.md) · [Storage](storage.md) · [Scheduling](scheduler.md)

A tool gives the agent a named operation it can discover through MCP. **Choose `action` by what the command needs, not by its name.** A unit test that needs no running services should omit `action`. An integration test that needs the API should use `"action": "test"`.

## Tool fields

Define tools under `repositories.<key>.tools.<name>` or `tools.<name>`. Both locations use the same fields. Repository tools inherit their repository key. A top-level tool can select a repository explicitly or work across the project.

| Field         | JSON type               | Required or default                                | Meaning                                                                                                                                    |
| ------------- | ----------------------- | -------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| `description` | String                  | Required, nonempty                                 | What the agent sees when choosing a tool. Mention prerequisites, side effects and whether the command starts anything.                     |
| `command`     | String                  | Required for ordinary commands, `start` and `test` | Bash command to run. See [service actions](#service-actions) for when `stop`, `status` and `logs` can omit it.                             |
| `repository`  | String                  | Inherited for nested tools, otherwise unbound      | Key such as `"api"`, not a path. Only set it on a top-level tool. It must name a configured repository.                                    |
| `action`      | String                  | `""`                                               | One of `start`, `stop`, `status`, `logs`, `test` or the empty string. Values are case-sensitive. An omitted action is an ordinary command. |
| `foreground`  | Boolean                 | `false`                                            | `true` makes Localdev supervise a long-running host command. Valid only for a `start` tool on a repository without `compose`.              |
| `env`         | Object of string values | No extra variables                                 | Adds variables to this tool’s process. Use `"PORT": "8080"`, not `"PORT": 8080`. Values are literal, not shell templates.                  |
| `exclusive`   | Boolean                 | `false`                                            | Requests an exclusive session for a scheduled command. See [exclusive work](#exclusive-work) before enabling it.                           |

Use [valid keys](project.md#validation-and-discovery) for tool names. Names are global across the project. Two repositories cannot both define `build`; use `api_build` and `worker_build`. Do not reuse a built-in name, even if a restricted harness hides that tool:

| Purpose                      | Reserved names                                                                                                                            |
| ---------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------- |
| Discovery and administration | `catalog`, `daemon_stop`                                                                                                                  |
| Workspace management         | `workspace_create`, `workspace_list`, `workspace_attach`, `workspace_detach`, `workspace_status`, `workspace_doctor`, `workspace_cleanup` |
| Preparation                  | `worktree_create`, `volume_prepare`                                                                                                       |
| Service reservations         | `session_acquire`, `session_continue`, `session_release`                                                                                  |
| Asynchronous work            | `queue_status`, `queue_cancel`, `operation_status`                                                                                        |

## Example: ordinary commands

This `config.json` expects `customer-api` to be a Go module beside the config file. It shows two ways to bind a tool to `api`, plus one project-wide tool.

```json
{
  "repositories": {
    "api": {
      "dir": "customer-api",
      "tools": {
        "api_unit_test": {
          "description": "Run uncached API unit tests without starting services.",
          "command": "go -C \"$LOCALDEV_REPO_DIR\" test -count=1 ./...",
          "env": { "GOWORK": "off" }
        }
      }
    }
  },
  "tools": {
    "api_revision": {
      "repository": "api",
      "description": "Record the selected API commit in the workspace build directory.",
      "command": "cd \"$LOCALDEV_REPO_DIR\"\ngit rev-parse HEAD > \"$LOCALDEV_ARTIFACTS/revision.txt\""
    },
    "show_workspace": {
      "description": "Print the active workspace directory.",
      "command": "pwd"
    }
  }
}
```

Ask the agent to record the API revision and run its unit tests. The revision file goes under `$LOCALDEV_WORKSPACE_DIR/build/api/`, not into the original checkout. Only the unit test gets the `GOWORK` override. An ordinary command still needs an attached workspace, but it can run while another workspace owns the API.

## Command directories

| Tool binding                                                                 | Working directory   | `LOCALDEV_REPO_DIR` |
| ---------------------------------------------------------------------------- | ------------------- | ------------------- |
| Repository with an editable worktree                                         | Worktree            | Worktree            |
| Repository on its shared default branch, ordinary command or `test`          | Workspace directory | Original checkout   |
| Repository on its shared default branch, `start`, `status`, `logs` or `stop` | Original checkout   | Original checkout   |
| Top-level tool without `repository`                                          | Workspace directory | Workspace directory |

Localdev runs commands with `/usr/bin/env bash -ec`, using the first `bash` on the daemon’s `PATH`. Use double quotes around paths and escape them in JSON as `\"`. For a sequence of commands, use `\n` inside the string or call a checked-in script. A nonzero exit reports failure. Ordinary commands time out after 20 minutes. Localdev returns the last 32,768 bytes of combined standard output and error, with surrounding whitespace trimmed. Save longer output under `LOCALDEV_ARTIFACTS`.

The daemon passes its environment, then the [workspace variables](../../README.md#variables-supplied-to-project-commands), then the tool’s `env`. It sets `LOCALDEV_SERVICE_LOG` separately for ordinary shell execution. Do not override workspace or Compose variables. A start tool’s `env` is not a shared service configuration: the status, stop and test tools each get their own environment. Do not place credentials in shared JSON or print them in tool output.

## Service actions

`start`, `stop`, `status` and `logs` require a repository. For a repository with any start tools, define exactly one `stop`, one `status` and one `logs` tool. Multiple start tools can select different modes for the same service. If **any** start mode is not foreground, all three companion tools need explicit commands.

| Action   | What happens when the agent calls it                                                                                                                                                                   |
| -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `start`  | Reserves the repository key, prepares storage and runs the command. With `foreground: false`, the command must return after startup. Make it wait for readiness, for example with Compose `up --wait`. |
| `status` | A zero exit means running. A nonzero exit produces a failed health result, not a release. Each probe has a 3-second timeout. Without a command, a supervised service uses process liveness.            |
| `logs`   | Runs the configured command or returns the last 100 lines of the supervised service log. Does not start the service.                                                                                   |
| `stop`   | Stops and releases only this repository in the owning session. The stop sequence has a 1-minute timeout. Without a command, Localdev stops the supervised process group.                               |
| `test`   | Runs against held services and any start tools the agent requests. A repository-bound test requires a recorded start for its repository. A reservation alone is insufficient.                          |

The scheduler reserves **repository keys**, not ports. Two modes using the same port should share a key. Different keys can still collide on a port. Localdev does not infer dependencies from names, Compose files or commands.

## Example: supervised host service

This complete config assumes `customer-api/cmd/server` is a Go server that reads `PORT`, listens on loopback and returns HTTP 200 at `/health`. It also needs `curl`. There is no Docker dependency.

```json
{
  "repositories": {
    "api": {
      "dir": "customer-api",
      "tools": {
        "api_start": {
          "description": "Start the local API on port 18080 and wait for its health endpoint.",
          "action": "start",
          "foreground": true,
          "command": "go run ./cmd/server",
          "env": { "PORT": "18080" }
        },
        "api_status": {
          "description": "Check whether the local API is ready.",
          "action": "status",
          "command": "curl -fsS --max-time 2 http://127.0.0.1:18080/health"
        },
        "api_logs": {
          "description": "Read the last 100 lines of the API log.",
          "action": "logs"
        },
        "api_stop": {
          "description": "Stop this workspace's API and release it.",
          "action": "stop"
        },
        "api_check": {
          "description": "Check the running API over HTTP. Select api_start if it is not running.",
          "action": "test",
          "command": "curl -fsS --max-time 2 http://127.0.0.1:18080/health"
        }
      }
    }
  }
}
```

Ask the agent to verify the API and release it. Localdev starts the server, probes readiness for up to about 20 seconds, then runs `api_check`. The supervisor captures output in `$LOCALDEV_WORKSPACE_DIR/api.log`. On release it sends the process group `SIGTERM` and allows 4 seconds before `SIGKILL` if the child is still running.

For a foreground tool, supply a single long-lived command. Localdev prefixes it with `exec`. Do not background it with `&`. If startup requires several steps, call a script that finishes by replacing itself with the server. A repeated start can reuse a healthy foreground process in the same directory, so stop and restart it if it does not reload changed code. Switching to a different start mode stops the previous one first.

For a script that manages its own background process, leave `foreground` false and implement all companion commands. The [web fixture script](../../evals/services/web-app/scripts/web.sh) checks both the workspace and listening PID before stopping its server. Never stop a process based on its port alone.

## How the agent selects services

These are MCP calls, **not fields in `config.json`**. `ID` stands for a workspace ID returned by Localdev. With the host example, the agent can start and check the API in a single call:

```text
api_check({"workspace":"ID","start":["api_start"]})
session_release({"workspace":"ID"})
```

With the [multi-repository fixture](../../evals/config.json), the agent can instead request `integration` with `start: ["api_start", "dataproc_start"]`. Localdev reserves both keys together and starts the tools in list order. Each entry must be a configured start tool for a distinct repository. A test also includes services already held by the workspace. A failed step does not roll back earlier starts. Inspect logs, then retry or release.

To reserve without starting processes, the agent passes **repository keys** in `services` to `session_acquire`. To start services before a test, it passes **tool names** in `start` to the test. A nonexclusive test with neither held services nor a start list cannot run. See [asynchronous requests](scheduler.md#asynchronous-requests) for waiting, cancellation and recovery.

## Exclusive work

Use `exclusive: true` when a tool needs all other scheduled sessions to yield, for example a hardware check that cannot run while any service is active. This example expects a project script in the original or selected `device` checkout.

```json
{
  "repositories": {
    "device": {
      "dir": "device-tools",
      "tools": {
        "device_check": {
          "description": "Run the hardware check alone, then release the session.",
          "command": "sh \"$LOCALDEV_REPO_DIR/scripts/check-device.sh\"",
          "exclusive": true
        }
      }
    }
  }
}
```

Unlike a normal command without an action, this one goes through the scheduler. Exclusivity belongs to the session and can outlast the command. Ask the agent to call `session_release` when finished. It does not block unscheduled commands or arbitrary shell processes. Put the flag on the scheduled tool the agent invokes: a test does not inherit `exclusive` from tools in its `start` list. `status`, `logs` and `stop` do not acquire new reservations.
