# Project settings

[Configuration reference](../../README.md#configuration-reference) · [Repositories](repositories.md) · [Tools](tools.md) · [Storage](storage.md) · [Scheduling](scheduler.md)

Use one shared JSON file to name your repositories and describe the tools an agent can call. Put machine-specific checkout locations in `personal.json`. Both files describe the project, not an individual task. The agent chooses its workspace, worktrees and services at runtime.

## Two-repository example

Suppose your team keeps a Go API and a worker in separate Git repositories:

```text
dev/
  config.json
  customer-api/
    go.mod
  batch-worker/
    go.mod
```

Save this as `dev/config.json` and pass `--config dev/config.json` to `install` and `doctor`, because this file lives beside the checkouts instead of the [default location](#configuration-file-location). Both repositories need a local `main` branch, or a [`defaultBranch`](repositories.md#repository-fields) that names the branch they use instead. No Docker services are needed for these tools.

```json
{
  "root": ".",
  "worktreePrefix": "team/tasks/",
  "repositories": {
    "api": {
      "dir": "customer-api",
      "tools": {
        "api_unit_test": {
          "description": "Run the customer API unit tests without starting services.",
          "command": "go -C \"$LOCALDEV_REPO_DIR\" test ./..."
        }
      }
    },
    "worker": {
      "dir": "batch-worker",
      "tools": {
        "worker_unit_test": {
          "description": "Run the batch worker unit tests without starting services.",
          "command": "go -C \"$LOCALDEV_REPO_DIR\" test ./..."
        }
      }
    }
  },
  "tools": {
    "show_task": {
      "description": "Show the current workspace ID and its directory.",
      "command": "printf '%s\\n' \"$LOCALDEV_WORKSPACE_ID\" \"$LOCALDEV_WORKSPACE_DIR\""
    }
  },
  "scheduler": {
    "idle": "10m",
    "success": "30s"
  }
}
```

After [connecting a harness](../../README.md#connect-a-harness), ask the agent: "Change the batch worker and run both test suites. Leave the API checkout alone." The agent can create a worktree for `worker` only. `worker_unit_test` reads that worktree, `api_unit_test` reads clean `main`, and `show_task` runs in the workspace directory. None of these tools reserves services, so the example’s scheduler overrides only matter once you add scheduled tools.

## Top-level fields

All six fields are optional. An empty object exposes Localdev’s built-in tools but defines no repositories or project commands.

| Field | JSON type | Default | Meaning |
| --- | --- | --- | --- |
| `root` | String | Directory containing the configuration file | Base directory for all repository `dir` values. Accepts an absolute path or a path relative to the config file. |
| `worktreePrefix` | String | `"localdev/"` | Literal prefix for new Git branches across all repositories. Include your own separator. See [branch examples](repositories.md#worktreeprefix). A developer can replace it in [`personal.json`](#local-paths-and-personaljson). |
| `repositories` | Object keyed by repository name | No repositories | Maps stable service keys such as `api` to [repository settings](repositories.md#repository-fields). The key does not have to match the directory name. |
| `tools` | Object keyed by tool name | No project-level tools | Defines [tools](tools.md#tool-fields) for the whole workspace or binds a tool to a repository with `repository`. |
| `scheduler` | Object | [Six default durations](scheduler.md#duration-fields) | Controls idle retention, retry windows, queue expiry and reservation claims for the entire project. Omitting a field preserves its own default. |
| `copyImage` | String | `"alpine:latest"` | Local Docker image used only for [cloning volumes](storage.md#clone-a-seed-volume). It does not select the image for an application service. |

## Configuration file location

Without `--config`, Localdev reads `config.json` or `config.jsonc` from `$XDG_CONFIG_HOME/localdev/`. When `XDG_CONFIG_HOME` is unset, that directory is `~/.config/localdev/`.

| Files in the default directory | Result |
| --- | --- |
| Only `config.json` | Localdev reads it as strict JSON. |
| Only `config.jsonc` | Localdev reads it as JSON with `//` and `/* */` comments and trailing commas. |
| Both | Localdev stops and asks you to remove one or pass `--config`. |
| Neither | Localdev stops and names both paths. |

Pass `--config PATH` to `install`, `doctor`, `validate` or `mcp` to read a different file. The file can have any name. A name ending in `.jsonc` selects the comment-tolerant format. Every other name is strict JSON.

`install` records the absolute path of the file it resolved, so a registered harness does not depend on its own environment. After you rename or move the file, the old registration points at a missing file. Remove it from the harness and run `install` again.

## Local paths and personal.json

`personal.json` overrides the shared `root` and `worktreePrefix` for one developer. Localdev always looks for it **beside the selected file**, not in the repository or the harness’s working directory. `personal.json` is strict JSON even beside a `.jsonc` file.

For example, if the shared config lives at `/opt/team/config.json` but your checkouts live under `/Users/sam/dev` and you want your own branch names, put this in `/opt/team/personal.json`:

```json
{
  "root": "/Users/sam/dev",
  "worktreePrefix": "sam/"
}
```

Both fields are optional. An omitted or empty value leaves the shared one unchanged.

| Field | Replaces | Behavior |
| --- | --- | --- |
| `root` | Top-level `root` | A relative path still resolves from the directory of the configuration file. |
| `worktreePrefix` | Top-level `worktreePrefix` | Localdev [checks it the same way](repositories.md#worktreeprefix) as the shared prefix. |

With the shared config at `/opt/team/config.json`, `root` resolves like this:

| Value of `root` | Resolved directory for `api` with `dir: "customer-api"` |
| --- | --- |
| Shared `"."`, no personal override | `/opt/team/customer-api` |
| Shared `"../projects"`, no personal override | `/opt/projects/customer-api` |
| Personal `"/Users/sam/dev"` | `/Users/sam/dev/customer-api` |
| Personal `"../local"` | `/opt/local/customer-api` |

`personal.json` accepts no other fields. It is not a general merge mechanism. Keep this file out of version control if the config directory is shared. Paths are not shell commands: `~` and `$HOME` are literal text here. The data home for the daemon is a [separate environment setting](../../README.md#settings-for-the-harness-and-localdev).

## Validation and discovery

Run `localdev validate` to check the configuration. It reads the selected file and the `personal.json` beside it, applies the rules below and stops at the first problem. The report names the file, plus the line and column for a JSON syntax error:

```console
$ localdev validate
/opt/team/config.json is valid (2 repositories, 6 tools)
$ localdev validate --config draft/config.jsonc
2026/12/24 09:30:00 /opt/team/draft/config.jsonc:8:49: invalid character '"' after object key:value pair
```

`validate` only reads the two files. It starts no daemon and creates no state, so you can run it at any time, including on a draft copy. It does not check that the checkouts, Compose files or Docker exist. Use `doctor` for that.

- Supply one JSON object per file. Use double quotes. Comments and trailing commas are valid only in a file whose name ends in `.jsonc`. Localdev rejects unknown fields and trailing JSON values. Use the field spelling shown in these guides.
- Repository, tool and volume keys match `^[a-z][a-z0-9_-]{0,55}$`: 1 to 56 characters, starting with a lowercase ASCII letter. `api_v2` and `batch-worker` work. `2api`, `Web` and `api.test` do not.
- Use unique keys in each JSON object. Tool names must also be unique across all repositories and top-level tools. Volume keys are local to a repository.
- Do not put MCP call arguments such as `workspace`, `start`, `services` or `async` in the config. See the [agent request examples](tools.md#how-the-agent-selects-services).
- `localdev doctor` checks the configuration, original Git checkouts, Compose file paths, required executables, daemon connection and harness registrations. It can start the daemon. It does not run your project commands or prove that every service can start.
- Ask the agent to inspect `catalog`. It should see repository keys, directories, default branches, Compose paths and volume policies, plus each configured tool’s description, repository and action. The catalog omits shell commands and tool environment values.

## Change an active configuration

The daemon compares the contents of both configuration files, the resolved root and the data directory. Even reformatting the shared file, editing a comment in a `.jsonc` file or adding `personal.json` can change that identity. A running daemon rejects a different configuration, and a restarted daemon refuses to open an existing workspace registry with a changed configuration.

1. Keep the original configuration in place. Ask the agents to finish pending work, release services and inspect remaining workspaces with `workspace_list` and `workspace_doctor`.
2. Preserve edits, ignored files and volume data you need. Releasing services keeps the workspace. **Cleanup removes the worktrees, build files, task containers, networks, volumes and saved operations.** Local Git branches remain. Git status does not list ignored files.
3. Have an unrestricted agent preview `workspace_cleanup` for each finished task. Review the plan before approving the confirmation token. Localdev blocks cleanup when Git reports uncommitted changes. If you still need a workspace, postpone the configuration change.
4. Once no workspaces remain, ask the agent to call `daemon_stop`. Edit the configuration, check it with `doctor` and restart the harnesses so they load the same settings and tool list.

If you edited the files too soon, restore the previous files and root to access the old workspaces. Do not delete the registry to bypass the check.
