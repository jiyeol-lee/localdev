# Localdev

Localdev is a local resource coordinator that allows multiple coding agents to develop and test different changes on the same machine without interfering with each other.

You [configure the project](#configure-a-project) and [connect a harness](#connect-a-harness) once. Then give the agent a task such as "Fix the API validation bug and run the integration tests." The agent discovers your project tools and Localdev’s built-in tools through the Model Context Protocol (MCP). You don’t need to start services or manage a queue from the terminal.

## Project structure

### Architecture

```text
   Claude Code       Codex        Antigravity      OpenCode
        |              |               |              |
   MCP adapter    MCP adapter     MCP adapter    MCP adapter
        |              |               |              |
        +--------------+-------+-------+--------------+
                               |
                          Unix socket
                               |
                 +-------------v-------------+
                 |      Localdev daemon      |
                 |                           |
                 |   Engine and scheduler    |---- SQLite
                 |   Workspaces and queue    |
                 +-------------+-------------+
                               |
             +-----------------+-----------------+
             |                 |                 |
        Git worktrees    Docker Compose    Host processes
```

Each harness starts an MCP adapter. The first tool call starts the shared daemon if needed. One agent can run the web app while another runs the API. If both need the API, the daemon queues the conflicting request without interrupting a running test.

Localdev manages two background roles internally. The daemon runs independently of any one agent, so disconnecting an agent doesn’t interrupt the others. A supervisor watches each managed command or foreground service and stops its process group if the daemon exits. Neither role needs a CLI command.

Localdev stores the database, workspaces, lock, daemon log and private Unix socket in `$XDG_DATA_HOME/localdev/`, or `~/.local/share/localdev/` by default. Keep the path to `daemon.sock` short enough for your operating system’s Unix socket limit.

**Upgrading from a different data directory?** The new installation starts with a separate registry. It does not import or delete old workspaces or Docker resources. Before replacing the binary, preserve your edits and data, finish pending work and release services using the previous version. Ask an unrestricted agent to stop the idle daemon with `daemon_stop`. Update your [Compose labels and resource names](docs/configuration/storage.md#compose-example) and restart all harnesses together. Use the previous version and configuration to access old tasks, never both versions at once.

### Terminology

| Term      | Meaning                                                                                                                                                   |
| --------- | --------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Workspace | A persistent task with its own identity, editable checkouts and data. It survives a service release or agent disconnect.                                  |
| Session   | A temporary reservation of services for one workspace. A reservation does not mean the services are running.                                              |
| Ticket    | A request for a set of services. It tracks who is waiting, what they need and which workspaces are blocking them.                                         |
| Operation | A saved asynchronous job. The agent can check its progress and retrieve its output or error after reconnecting.                                           |
| Lease     | A token identifying the current reservation. It prevents an outdated release request from stopping a newer session. The adapter handles it for the agent. |
| Engine    | The part of the daemon that checks ownership, schedules requests, runs tools and saves state.                                                             |

## Connect a harness

Use Go 1.25 or later, a C compiler, Git and Bash. Projects that use Compose or Docker volumes also need Docker and Compose. Build the binary where you plan to keep it, or install a release with `go install github.com/jiyeol-lee/localdev@latest`, which puts `localdev` in your Go bin directory. Save the project configuration as `~/.config/localdev/config.json` or `config.jsonc`.

```sh
go build -o localdev .
./localdev install --all
./localdev doctor
```

To keep the configuration elsewhere, add `--config /absolute/path/to/config.json` to both commands. See [where Localdev finds the configuration](docs/configuration/project.md#configuration-file-location).

Restart the harness after installation. Ask the agent to list the repositories and tools available through Localdev. Its answer should match your project configuration.

### Setup commands and options

| Command or option                          | When to use it                                                                                                                                                                                                                             |
| ------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `localdev install HARNESS [--config PATH]` | Register one harness using `codex`, `claude`, `antigravity` or `opencode`. Use `--all` for every installed harness. The installer pins the binary, config and data home, verifies registration and refuses to overwrite a different entry. |
| `localdev doctor [--config PATH]`          | Check Git, Bash, repository paths, configured Docker dependencies, daemon connectivity and harness registrations. This can start the daemon. Missing harnesses are reported but are not required.                                          |
| `localdev validate [--config PATH]`        | Check that the configuration and the `personal.json` beside it parse and follow Localdev’s rules. It names the file of a problem, plus the line and column of a JSON syntax error. It only reads the files, so it starts no daemon.        |
| `localdev upgrade`                         | Install the newest release over this binary when it is newer than the running version. Otherwise change nothing. See [upgrade Localdev](#upgrade-localdev).                                                                                |
| `--config PATH`                            | Read this configuration file instead of the one in the [default location](docs/configuration/project.md#configuration-file-location).                                                                                                      |
| `localdev -h` or `localdev --help`         | Show setup help. Both flags also work after a command, for example `localdev install -h` or `localdev doctor --help`.                                                                                                                      |
| `localdev -v` or `localdev --version`      | Print the application version advertised to MCP clients. Help and version need no configuration and do not start a daemon.                                                                                                                 |

### Manual MCP registration

If your harness needs a manual connection, configure it to launch the stdio adapter as shown below. Replace both paths. The harness starts the adapter, not the person using it.

```json
{
  "mcpServers": {
    "localdev": {
      "command": "/absolute/path/to/localdev",
      "args": ["mcp", "--config", "/absolute/path/to/config.json"]
    }
  }
}
```

Both options are optional. Without `--config`, the adapter reads `config.json` or `config.jsonc` from the [default location](docs/configuration/project.md#configuration-file-location), so `"args": ["mcp"]` is enough when the file lives there. Without `--data-home DIR`, it uses `XDG_DATA_HOME`.

The adapter resolves both defaults from the harness’s environment. All harnesses must use the same configuration and data home, so pin both when your harnesses run with different environments. `localdev mcp --help` describes these arguments.

### How agents use Localdev

Localdev sends workflow instructions during MCP initialization. If a harness ignores them, add this guidance to the project:

> Read-only inspection needs no setup. Before editing or testing, use `workspace_create` with a descriptive name or `workspace_attach` with a known ID. Use `workspace_list` to find existing work and ask if ambiguous. Save the ID and pass it as `workspace`. Use `worktree_create` only for repositories you intend to edit. Edit only the returned checkouts. Choose project tools from `catalog`, run tests through Localdev and release services with `session_release` after related retries. Run `workspace_doctor` and ask before confirming cleanup.

Every creation gets a unique ID, even for repeated names. One live MCP process controls a named workspace at a time. For an explicit handoff, release services and call `workspace_detach`, then call `workspace_attach` from the other client. An exited adapter also allows reattachment. After a daemon restart, attach again. Workspaces persist until you clean them up.

Localdev trusts the local user. Ownership checks distinguish MCP processes, so conversations sharing one adapter must use separate workspace IDs. Localdev coordinates requests made through its tools. It cannot prevent an agent from bypassing coordination with direct shell commands.

### Upgrade Localdev

`localdev upgrade` installs the newest release over the binary you run it from, so harness registrations keep working without another `install`. When no newer release exists, it names the latest one and changes nothing.

1. Ask the agents to finish pending work and release their services.
2. Ask an unrestricted agent to call `daemon_stop`. A daemon that keeps running stays on the previous version.
3. Run `localdev upgrade`.
4. Restart the harnesses.

The command compares `localdev --version` with the highest `vMAJOR.MINOR.PATCH` tag of the [GitHub repository](https://github.com/jiyeol-lee/localdev) and ignores pre-release tags. It builds the release with `go install github.com/jiyeol-lee/localdev@TAG`, which needs the same Go toolchain and C compiler as the first build. If the build fails, the current binary stays in place.

## Configure a project

The project configuration tells the agent which tasks it can perform. Localdev provides built-in tools for workspaces, scheduling and cleanup. You define the commands for your project, including builds, service startup and tests. Write descriptions that help the agent choose the right tool for a request.

For example, place this `config.json` beside a Go repository named `customer-api`. When you ask "Run the API unit tests," the agent can select `api_unit_test` without reserving a service.

```json
{
  "root": ".",
  "repositories": {
    "api": {
      "dir": "customer-api",
      "tools": {
        "api_unit_test": {
          "description": "Run the API's Go unit tests without starting services.",
          "command": "go -C \"$LOCALDEV_REPO_DIR\" test ./..."
        }
      }
    }
  }
}
```

`root` resolves relative to the configuration file. Each agent can use a repository’s clean local default branch as input or create a worktree for edits. The default branch is `main` unless the repository sets [`defaultBranch`](docs/configuration/repositories.md#repository-fields). Only load trusted configurations. Commands and setup scripts run as your local user without a sandbox.

### Configuration reference

Each guide includes field types, defaults, constraints and examples. Start with the project guide if you’re putting together a configuration for your team.

| Guide                                                            | Fields and examples                                                                                            |
| ---------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------- |
| [Project settings](docs/configuration/project.md)                | All top-level fields, a two-repository `config.json`, `personal.json` overrides and safe configuration changes |
| [Repositories and worktrees](docs/configuration/repositories.md) | `dir`, `defaultBranch`, `worktreePrefix`, `beforeCreate`, `afterCreate` and copying ignored settings           |
| [Tools and services](docs/configuration/tools.md)                | `description`, `command`, `repository`, `action`, `foreground`, `env`, `exclusive` and a complete host service |
| [Docker Compose and volumes](docs/configuration/storage.md)      | `compose`, `volumes`, `strategy`, `source`, `copyImage` and matching Compose YAML                              |
| [Scheduling](docs/configuration/scheduler.md)                    | `idle`, `success`, `failure`, `contended`, `claim`, `abandon` and a timed handoff                              |
| [Environment variables](#environment-variables)                  | Harness settings, command paths, logs, build output and Docker names                                           |

For a larger example, see the [eight-repository evaluation configuration](evals/config.json). The [evaluation runner](evals/README.md) supplies its seed volumes and helper executables.

**Before changing a configuration in use**, preserve edits and data, finish pending work and release services. Localdev rejects configuration changes while workspaces remain. Follow the [configuration change checklist](docs/configuration/project.md#change-an-active-configuration) before editing either JSON file.

## Environment variables

### Settings for the harness and Localdev

| Variable              | Purpose                                                                                                                                     |
| --------------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `XDG_CONFIG_HOME`     | Base directory for the default configuration file. Defaults to `$HOME/.config`. The installer pins the resolved file for the harness.       |
| `XDG_DATA_HOME`       | Base directory for the socket and persistent state. Defaults to `$HOME/.local/share`. The installer pins this location for the harness.     |
| `HOME`                | Home directory used for default paths and harness registration checks.                                                                      |
| `PATH`                | Where Localdev finds Git, Bash, Docker, harness executables and project commands.                                                           |
| `CLAUDE_CONFIG_DIR`   | Overrides the directory where Localdev checks Claude Code’s `.claude.json`.                                                                 |
| `LOCALDEV_MCP_LOG`    | Optional file for newline-delimited JSON records of MCP tool calls, including workspace and operation IDs when available.                   |
| `LOCALDEV_RESTRICTED` | Set to `1` to hide `workspace_cleanup` and `daemon_stop` from the MCP client. This does not sandbox the agent.                              |
| `LOCALDEV_THREAD`     | Legacy thread identity. A nonempty value reuses a workspace for that thread and hides the same two tools. Leave unset for named workspaces. |

### Variables supplied to project commands

Commands inherit the daemon’s environment. Each tool can add its own variables through its `env` object. Localdev also supplies these values to repository commands and worktree setup scripts unless noted. Its own variables start with `LOCALDEV_`, so they cannot replace a variable your project already uses, such as `ARTIFACTS` or `SOURCE_DIR`. `COMPOSE_FILE` and `COMPOSE_PROJECT_NAME` keep the names Docker Compose reads.

| Variable                     | Value                                                                                                                                                                                |
| ---------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `LOCALDEV_WORKSPACE_ID`      | Unique task ID                                                                                                                                                                       |
| `LOCALDEV_WORKSPACE_DIR`     | Task directory                                                                                                                                                                       |
| `LOCALDEV_SOURCE_DIR`        | Original repository checkout                                                                                                                                                         |
| `LOCALDEV_WORKTREE_DIR`      | Editable checkout, empty if none is selected. During `beforeCreate` this is the planned destination.                                                                                 |
| `LOCALDEV_REPO_DIR`          | Selected input checkout, either the worktree or the shared default branch                                                                                                            |
| `LOCALDEV_ARTIFACTS`         | Build output path for this workspace and repository                                                                                                                                  |
| `LOCALDEV_SERVICE_LOG`       | Log path for configured shell commands. Setup hooks and supervised foreground processes do not receive this variable from Localdev. Foreground output goes to the log automatically. |
| `LOCALDEV_CONTAINER_PREFIX`  | `localdev-<workspace>-` prefix for container names                                                                                                                                   |
| `LOCALDEV_WORKSPACE_NETWORK` | `localdev-<workspace>` network shared by repositories in this workspace                                                                                                              |
| `COMPOSE_FILE`               | Selected Compose file, only for repositories with `compose`                                                                                                                          |
| `COMPOSE_PROJECT_NAME`       | `localdev-<workspace>-<repository>` when `compose` is set                                                                                                                            |
| `LOCALDEV_VOLUME_<key>`      | `localdev-<workspace>-<repository>.<key>` for each configured volume                                                                                                                 |

### Test and evaluation settings

`LOCALDEV_DOCKER_TEST=1` enables the optional Docker isolation test with a local Docker daemon and cached `alpine:latest` image. `LOCALDEV_CHROMIUM` selects the browser executable for evaluations. The evaluation scripts accept a local Unix socket through `DOCKER_HOST` and unset `DOCKER_CONTEXT`. See the [evaluation guide](evals/README.md) for the separate test environment and agent suites.
