# Repositories and worktrees

[Configuration reference](../../README.md#configuration-reference) · [Project settings](project.md) · [Tools](tools.md) · [Storage](storage.md)

Give each repository a stable key under `repositories`. An agent uses that key to select a checkout, and the scheduler uses the same key to reserve a service. For example, `web` can point to a directory named `web-app`. The agent requests `web`, not `web-app`.

## Repository fields

These fields belong at `repositories.<key>`. Only `dir` is required.

| Field           | JSON type                   | Default             | Behavior                                                                                                                                             |
| --------------- | --------------------------- | ------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| `dir`           | String                      | Required            | Local path from the project’s resolved `root` to the original Git checkout. Use `"."` if `root` is the checkout itself.                              |
| `defaultBranch` | String                      | `"main"`            | Local branch that new worktrees start from. Without a worktree, the original checkout must be clean and on this branch before a tool can use it.     |
| `compose`       | String                      | No Compose file     | Path relative to the selected checkout, for example `"infra/compose.yaml"`. Enables [Compose validation](storage.md#compose-example) before startup. |
| `volumes`       | Object keyed by volume name | No managed volumes  | [Storage policies](storage.md#volume-fields) for this repository. Localdev also prepares these for a host service without `compose`.                 |
| `tools`         | Object keyed by tool name   | No repository tools | [Commands and service actions](tools.md) that inherit this repository. Do not set a second `repository` inside these tools.                          |
| `beforeCreate`  | String                      | No precondition     | Bash command in the original checkout before Git creates a worktree. A nonzero exit prevents creation.                                               |
| `afterCreate`   | String                      | No setup            | Bash command in the new worktree after Localdev records its path. A nonzero exit leaves the worktree available for inspection and retry.             |

Set `defaultBranch` on each repository whose default branch is not `main`, for example `"defaultBranch": "master"`. Localdev checks the name with Git’s branch-name validator and uses the local branch as it is. It never fetches or switches branches in the original checkout.

`dir` must be nonempty. Both `dir` and a nonempty `compose` must be relative paths that stay inside their respective base directories after path cleaning. `/opt/api` and `../api` are not valid `dir` values. Move the common parent into [the top-level `root`](project.md#local-paths-and-personaljson) instead. This is a path check, not a filesystem sandbox.

## Which checkout does a tool use?

| Situation                                                        | Input selected by Localdev                                                                               |
| ---------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| The workspace has a worktree for the repository                  | That editable checkout, including uncommitted changes                                                    |
| No worktree, original checkout is on its clean default branch    | The original checkout. Git must report no changes, including untracked files that are not ignored.       |
| No worktree, original checkout is dirty or on a different branch | Repository commands fail. Ask the agent to create a worktree or restore a clean default branch yourself. |
| A different repository in the same workspace has edits           | No effect on this repository’s selection                                                                 |

The default branch is the repository’s [`defaultBranch`](#repository-fields), which is `main` unless you set it.

`workspace_create` creates a task record. It does not check out every repository. When the agent calls `worktree_create` for `web`, Git creates a new branch from the **local default branch** at `$LOCALDEV_WORKSPACE_DIR/repos/web`. It does not fetch, copy your current branch’s uncommitted changes or start services. The selected input and a command’s working directory can differ. See [command directories](tools.md#command-directories).

## worktreePrefix

Set this string at the **top level** of `config.json`, not inside a repository. To use a different prefix for yourself only, set it in [`personal.json`](project.md#local-paths-and-personaljson). Localdev appends the workspace ID directly. The workspace’s human-readable name is not part of the branch.

| Setting         | Branch for an illustrative ID `abc123` |
| --------------- | -------------------------------------- |
| Omitted or `""` | `localdev/abc123`                      |
| `"team/tasks/"` | `team/tasks/abc123`                    |
| `"fix-"`        | `fix-abc123`                           |
| `"task"`        | `taskabc123`                           |

Localdev checks a custom prefix with Git’s branch-name validator using a sample suffix. Spaces and `..` are examples of invalid branch content. Git still checks for conflicts with existing branches when creating the worktree. The prefix does not change checkout paths, Docker names or the base branch.

## Example: copy a developer setting once

Place `config.json` beside a `web-app` checkout that has a readable, Git-ignored `.env`. The application must know how to load `.env` itself. Copying a file does not export its contents to commands.

```json
{
  "worktreePrefix": "team/tasks/",
  "repositories": {
    "web": {
      "dir": "web-app",
      "beforeCreate": "test -r .env",
      "afterCreate": "if [ ! -e .env ]; then cp \"$LOCALDEV_SOURCE_DIR/.env\" .env; fi",
      "tools": {
        "web_check_settings": {
          "description": "Check that the selected web checkout has a readable .env without printing its contents.",
          "command": "test -r \"$LOCALDEV_REPO_DIR/.env\" && echo ready"
        }
      }
    }
  }
}
```

Ask the agent to create a web worktree and check its settings. For workspace `abc123`, expect branch `team/tasks/abc123`, a separate `.env` in the worktree and output `ready`. A second call for the same workspace and repository returns the existing checkout without copying over local changes.

## Hook execution and recovery

Both hooks run through `/usr/bin/env bash -ec` as part of `worktree_create`, without a service reservation, so they can use Bash syntax. They are not separate MCP tools. Each invocation has its own shell, so exporting a variable in `beforeCreate` does not carry it into `afterCreate`. For longer setup, call a script such as `scripts/setup-worktree.sh` from the hook.

| Value                                     | `beforeCreate`                            | `afterCreate`                                                                                                       |
| ----------------------------------------- | ----------------------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| Working directory and `LOCALDEV_REPO_DIR` | Original checkout                         | New worktree                                                                                                        |
| `LOCALDEV_SOURCE_DIR`                     | Original checkout                         | Original checkout                                                                                                   |
| `LOCALDEV_WORKTREE_DIR`                   | Planned destination                       | Existing worktree                                                                                                   |
| If the command fails                      | Fix the precondition, then retry creation | Inspect the checkout, fix the cause and retry `worktree_create`. Only the unfinished post-creation hook runs again. |

Make `afterCreate` safe to repeat after partial execution. In the example, the existence check protects a file the agent has already modified. Hooks receive the [workspace environment](../../README.md#variables-supplied-to-project-commands), not an individual tool’s `env`. Create any directories you need before writing into them.
