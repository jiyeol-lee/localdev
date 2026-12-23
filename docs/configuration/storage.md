# Docker Compose and volumes

[Configuration reference](../../README.md#configuration-reference) · [Project settings](project.md) · [Repositories](repositories.md) · [Tools](tools.md)

Use `compose` to select a Compose file and `volumes` to give each workspace its own persistent data. You can use either independently. Omit both for a host-only repository with no managed Docker storage.

## Storage fields

| Field path | JSON type | Required or default | Meaning |
| --- | --- | --- | --- |
| `repositories.<repo>.compose` | String | Omitted or `""` disables Compose preparation | File relative to the selected repository checkout. Absolute paths and paths escaping the checkout are invalid. A Compose repository cannot use `foreground: true`. |
| `repositories.<repo>.volumes` | Object keyed by volume name | No managed volumes | Declares the Docker volumes Localdev prepares before starting this repository. Keys must match the Compose volume declarations when using Compose. |
| `copyImage` | String | `"alpine:latest"` | Top-level setting for all volume copies. The image must already exist locally and support `cp -a`. It does not affect empty volumes. |

## Volume fields

Each entry in `repositories.<repo>.volumes.<key>` describes **one** external Docker volume. The same key can appear in several repositories with different policies. Use [valid Localdev names](project.md#validation-and-discovery). Prefer underscores to hyphens in volume keys so their generated variable names work in shell and Compose interpolation.

| Field | JSON type | Requirement | Effect |
| --- | --- | --- | --- |
| `strategy` | String | Required. Exactly `"empty"` or `"clone"`. | `empty` starts with a new volume. `clone` copies an existing local Docker volume once. |
| `source` | String | Required for `clone`. Omit or leave empty for `empty`. | Existing Docker volume name, not a path, container or another config key. It must start with an ASCII letter or digit, followed only by letters, digits, `.`, `_` or `-`. |

`empty` means empty **at initial creation**, not on every start. The application can initialize the volume. Both strategies reuse the workspace’s own data across restarts and service releases. Another workspace gets a different volume.

## Compose example

This pair runs a Redis cache on the workspace network. It requires Docker Compose with `up --wait`, a local `redis:7-alpine` image and a Git checkout named `cache-service` beside `config.json`. It does not publish a host port.

**`config.json`**

```json
{
  "repositories": {
    "cache": {
      "dir": "cache-service",
      "compose": "compose.yaml",
      "volumes": {
        "data": { "strategy": "empty" }
      },
      "tools": {
        "cache_start": {
          "description": "Start this workspace's Redis cache and wait for readiness.",
          "action": "start",
          "command": "docker compose up -d --wait --wait-timeout 30 --pull never"
        },
        "cache_status": {
          "description": "Check that Redis answers PING.",
          "action": "status",
          "command": "docker compose exec -T cache redis-cli ping | grep -Fx PONG"
        },
        "cache_logs": {
          "description": "Read recent Redis logs for this workspace.",
          "action": "logs",
          "command": "docker compose logs --tail 50 cache"
        },
        "cache_stop": {
          "description": "Stop this workspace's cache and keep its data.",
          "action": "stop",
          "command": "docker compose stop cache"
        }
      }
    }
  }
}
```

**`cache-service/compose.yaml`**

```yaml
services:
  cache:
    image: redis:7-alpine
    container_name: "${LOCALDEV_CONTAINER_PREFIX:?}cache"
    labels:
      io.localdev.workspace: "${LOCALDEV_WORKSPACE_ID:?}"
    networks: [workspace]
    volumes:
      - data:/data
    healthcheck:
      test: ["CMD", "redis-cli", "ping"]
      interval: 1s
      timeout: 2s
      retries: 20
networks:
  workspace:
    external: true
    name: "${LOCALDEV_WORKSPACE_NETWORK:?}"
volumes:
  data:
    external: true
    name: "${LOCALDEV_VOLUME_data:?}"
```

Ask the agent to start the cache, check its status and release it. `cache_status` should report a running service with `PONG`. The stop command targets this Compose project and preserves the volume. The `:?` expressions make Compose fail if a required Localdev variable is missing or empty.

### How names resolve

For an illustrative workspace ID `abc123` and repository key `cache`, Localdev supplies:

| Variable or label | Example value |
| --- | --- |
| `COMPOSE_FILE` | `<selected-checkout>/compose.yaml` |
| `COMPOSE_PROJECT_NAME` | `localdev-abc123-cache` |
| `LOCALDEV_CONTAINER_PREFIX` | `localdev-abc123-` |
| `LOCALDEV_WORKSPACE_NETWORK` | `localdev-abc123` |
| `LOCALDEV_VOLUME_data` | `localdev-abc123-cache.data` |
| `io.localdev.workspace` label in the YAML | `abc123` |

The network is shared across repositories in one workspace. The project and volume names include the repository key as well. The container prefix does **not** include that key, so give supporting containers distinct names across repositories. For example, use `api-db` and `worker-db` rather than naming both `db`.

### What Localdev checks before startup

1. It finds or creates the workspace network and resolves the selected file with `docker compose config --format json`. Resolution uses the daemon and workspace environment, not the start tool’s `env` overrides.
2. It checks that a primary service named after the repository key exists. Its `container_name` must be exactly the container prefix followed by that key. Every other service must also use the prefix and carry the correct workspace label.
3. All networks must be external and resolve to `LOCALDEV_WORKSPACE_NETWORK`. Each service must join the workspace network. Explicit `network_mode`, including host networking, and extra shared networks are rejected.
4. The resolved named volumes must match the configured keys exactly. Each must be external and use the matching `LOCALDEV_VOLUME_<key>` value. Localdev prepares the volumes and then runs the configured start command.

Declaring `compose` alone does not start anything. The `start` command must start the project and wait for readiness. Localdev does not assign host ports or isolate arbitrary bind mounts. Avoid shared writable host paths and write stop commands that affect only the current project.

## Clone a seed volume

To start each cache workspace with the same initial data, use this alternative configuration with the same Compose file. It illustrates storage preparation only. Keep the four `tools` definitions from the earlier example if the agent also needs to start Redis.

```json
{
  "copyImage": "alpine:latest",
  "repositories": {
    "cache": {
      "dir": "cache-service",
      "compose": "compose.yaml",
      "volumes": {
        "data": { "strategy": "clone", "source": "redis_seed" }
      }
    }
  }
}
```

The `redis_seed` volume must exist and no running container may use it. Prepare a consistent, stopped seed compatible with the destination service. Localdev copies files, not a database-level backup. The helper mounts the source read-only and the new volume writable, disables networking and runs `cp -a /seed/. /copy/` without pulling the image. Pull the copy image once before the first clone, for example with `docker pull alpine:latest`. Localdev uses whichever version of that tag is cached and never updates it.

Alpine’s `cp` keeps names, content, ownership and modes but truncates modification times to whole seconds. If a tool depends on finer timestamps, set `copyImage` to an image with GNU coreutils, such as `ubuntu:24.04`.

The agent can prepare one volume before startup with `volume_prepare({"workspace":"ID","repository":"cache","volume":"data"})`. Here `data` is the configuration key, not `redis_seed` or the generated Docker name. If you declare volumes without `compose`, the agent still gets `LOCALDEV_VOLUME_<key>` variables, but your commands must mount or use the volumes themselves.

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| `clone source missing` or `stop source containers before cloning` | Verify the source name and Docker context. Do not stop another task’s database to obtain a copy. |
| `volume ownership conflict` | A same-named volume exists without the expected workspace label. Inspect ownership before changing anything. |
| `incomplete volume initialization` or `previous volume missing` | The volume and Localdev’s initialization marker disagree. Ask the agent to run `workspace_doctor` and inspect the data before retrying. Localdev will not silently replace it. |
| A service fails after Compose validation | Check the start command, image availability, health checks and logs. A failed start does not undo earlier steps. |

`session_release` stops services without deleting managed volumes. Approved `workspace_cleanup` removes the workspace’s labeled Docker resources, including its data volumes. Preserve needed data first. See [changing an active configuration](project.md#change-an-active-configuration).
