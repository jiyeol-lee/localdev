# Concurrent localdev evaluations

To check Localdev itself, run the coordination suite. It uses four scripted MCP clients, the Localdev binary and all eight fixture repositories. It needs Git, Go 1.25 or later with cgo, and cached Go modules. It does not use models, Docker, a browser, Bun or `./evals/cache`.

```sh
./evals/run --suite coordination
```

## Coordination scenarios

The suite controls the order of requests so a run cannot pass without a conflict. Each repository has a supervised host process that binds a single Unix socket in the run directory. Two workspaces cannot serve the same repository at once. The runner reads the workspace ID, checkout path, settings and PID from each live process independently of the scheduler’s status.

| Task | Editable repositories | What the runner checks |
| --- | --- | --- |
| Directory | `web`, `api` | Hold an integration test open, fail it deliberately, then retry while another workspace waits. Reuse the original processes and release only the API. |
| Delivery | `events`, `notifications` | Start both while the directory test is running. Release notifications without restarting the event worker. |
| Forecast | `api`, `dataproc`, `algo` | Request five services together, including `planning` and `notifications` from clean main. Wait for both owners without a partial reservation or early startup. Read the edited API settings while queued, reconnect, then run once after handoff. |
| Summary | `ai` | Request planning behind forecast even though planning is currently free. Cancel that request and run the unrelated summary service while forecast still waits. |

The runner also checks that another client cannot cancel forecast, the three unrelated processes keep their PIDs through handoff, and the final release leaves no sessions, queued requests or service sockets. It restarts the daemon and retrieves the completed forecast result without rerunning the test. The directory test’s initial failure is intentional. Failing to observe it or to retry successfully fails the suite.

Inspect `report.json` in the printed run directory. `coordination.Checks` lists completed checks, `Blockers` records the forecast owners before and after reconnect, after the first release and after retry, and `Handoff` shows the final service assignments. Match `Operations` and `Workspaces` to `coordination.mcp` for individual calls. A failed run exits nonzero and includes the error.

The host processes exercise scheduling and worktree selection, not application behavior or Docker isolation. Use `--smoke` for the container stack and the live suites for agent behavior.

## Application and agent evaluations

For Docker-backed suites, prepare dependencies once with `./evals/cache` (network access for packages and container images). From the checkout, launch three agents and check the resulting workspaces with one command.

```sh
./evals/run
```

The runner shuffles Codex, Claude Code, Antigravity CLI and OpenCode among the tasks in a suite. Each available CLI receives one request before any CLI repeats. It prints the seed and assignments. Reuse a seed with the same available pool for the same assignment. Generation, timing and scheduling can vary.

```sh
./evals/run --suite install
./evals/run --suite harnesses
./evals/run --suite iterative
./evals/run --smoke
./evals/run --seed 42
./evals/run --harnesses codex,claude
```

Use `--suite install` to exercise the four installed CLIs under a temporary home. It runs without model calls, Docker or the cache step. It verifies repeat registration, preservation of existing entries, rejection of a conflicting registration, `doctor` and MCP tool discovery with a minimal configuration. The run writes `report.json`, `doctor.txt` and `smoke.mcp`.

Use `--smoke` without model calls. Three persistent MCP clients create named workspaces without thread IDs. They check recorded reservations with `workspace_status` and verify live services with `workspace_status({"refresh":true})`. The run checks tool discovery, duplicate names, reservation without startup, cancellation, rejection of foreign control, and recovery of a queued request after the client disconnects. It also verifies that the completed result survives detachment and a daemon restart. Set `LOCALDEV_CHROMIUM` to an installed Chromium executable to also submit a plan in a real browser and check its Socket.IO response. It starts the SPA in one workspace and the API in another, checks that both are live, then requests E2E in the first workspace and checks that it waits for the API. It also covers all eight worktree hooks, a worker-only checkout, real database volumes and plan delivery.

The `baseline`, `iterative` and `harnesses` suites start actual model sessions using your existing logins. These can consume credits. The models receive synthetic customer data and local source. The application has no remote dependencies. Run with trusted local tools on a development machine. The workspace controls protect operations routed through MCP. They are not an OS sandbox.

## Choose the scope

Use `harnesses` for one round of scenarios 003–006, one task per CLI. It requires all four CLIs and Chromium. A missing release fails the run even when the grader can safely stop the idle session and inspect the result. An uncontested run remains inconclusive. The smoke run verifies asynchronous queueing by holding the API in a second workspace until the requesting MCP client sees the blocker.

The default `baseline` suite checks whether basic development and read-only research can coexist. Use `iterative` before changing the scheduler, service lifecycle or workspace handling. It runs three agents concurrently twice, so budget for six CLI sessions. Select Chrome or Chromium with `LOCALDEV_CHROMIUM` if the runner cannot find it automatically.

| Scenario | What the runner verifies |
| --- | --- |
| [001 · Duplicate email](scenarios/001-bug-fix-duplicate-emails.md) | PostgreSQL rejects a case variant and retains the original spelling. |
| [002 · Customer phone](scenarios/002-feature-customer-phone.md) | A separate migration with the same sequence number adds a nullable field. |
| [003 · Import research](scenarios/003-research-customer-imports.md) | Source inspection leaves no workspace and no edits. |
| [004 · Archiving](scenarios/004-customer-archiving.md) | A migration and API filter hide archived rows. A later request adds explicit status selection. |
| [005 · Budget imports](scenarios/005-budget-import-validation.md) | A request crosses the API, queue and worker. The follow-up accepts zero cents without rounding. |
| [006 · Directory search](scenarios/006-directory-search-and-refresh.md) | Chromium checks phone and email filtering, then a failed refresh, retry and stale records. |

In scenarios 004–006 the runner sends only the text before the Markdown `## Follow-up` heading initially. After all three agents finish and release their services, the runner checks each implementation independently. It starts a fresh CLI invocation with the same harness, workspace, previous answer and edited paths for the follow-up. The agent can inspect its existing worktree. It does not need a provider-specific conversation ID.

After the agents disconnect, the grader attaches to each workspace through its own MCP client. It runs the submitted Go tests in each edited backend checkout, reserves the selected repositories together with `session_acquire` and invokes their configured start tools. Grader calls stay out of the agent traces and do not count as agent verification.

The grader checks the running application separately. The second round repeats the first round’s checks and adds new ones. The backend checks also read a marker written to each workspace’s reports database in round one. The UI check uses local intercepted API responses, including an HTTP 503. Each follow-up must change the original checkout. Both rounds must pass. Stop and restart events count against a task during active integration, except for that task’s own Compose project during its explicit startup step. A frontend-only task must have no Docker starts. A run with no observed contention is inconclusive even if the application checks passed.

## Prerequisites

Use macOS or Linux with Git, Go 1.25 or later with cgo and cached coordinator modules, Bun, Yarn, Vite 8, curl, lsof, SQLite CLI and Docker Compose with BuildKit. Live runs need at least one signed-in CLI (`codex`, `claude`, `agy` or `opencode`). The [cache script](cache) builds a pinned GoAWS image and installs the locked Socket.IO and browser dependencies outside your checkout. Preload `postgres:15`, `redis:7-alpine` and `alpine:latest`. The cache script also provisions `oven/bun:1.3.5-alpine`. No AWS credentials or hosted application endpoints are used.

Only the UI, API, AI HTTP endpoint, planning endpoint and Socket.IO server publish loopback ports (18430, 18945, 18432, 18436, 18433). Queue consumers and databases have no published ports. The runner locks concurrent independent runs because they have separate daemons.

## What runs

Each directory in [services](services) seeds a separate local Git repository. The Go services have entry points under `cmd/server` or `cmd/worker`. Notifications uses TypeScript, Bun and Socket.IO. Each backend has its own Dockerfile and Compose file. [web-app](services/web-app) is a Vite SPA with HTML, CSS and JavaScript modules under `src`. Run `yarn start` in its directory. Web startup is independent of Docker and the API. [Fixtures](fixtures) contain only synthetic environment values and data. The runner seeds each source volume and stops the source databases before copying. [Configuration](config.json) binds each repository’s tool descriptions, setup scripts and volume policies to its Compose file.

| Repository | Environment destination | Storage |
| --- | --- | --- |
| customer-api | `config/runtime.env` | Cloned customer PostgreSQL, empty reports PostgreSQL and records |
| batch-worker | `src/.env` | Cloned batch PostgreSQL and empty records |
| notification-service | `.env` | Cloned Redis and empty records |
| scoring-worker | `solver/local.env` | Cloned records |
| planning-service | `.env` | Empty records |
| event-worker | `.env` | Cloned records |
| summary-service | `src/.env` | Empty records |
| web-app | `config/web.env` | Stateless |

Each repository’s `afterCreate` script copies its ignored developer settings from the source checkout to the same relative path in the worktree. Choose the specific start, stop, status or logs tool for each service. The local SPA target proxies API requests only to the matching workspace. The staging target uses offline fixture data by default. Set `STAGING_API_URL` in the web environment file for an explicitly configured staging deployment outside the local evals.

`api_unit_test` and `dataproc_unit_test` run Go tests without reserving any services. `integration` checks migrations and the customer directory. `pipeline_test` exercises all seven backends. `e2e` checks the pipeline and the SPA proxy. None chooses a start mode automatically. For example, in a job directory:

```sh
./dev workspace_create '{"name":"Customer archive"}'
./dev web_start_staging '{"workspace":"ID"}'
./dev web_status '{"workspace":"ID"}'
./dev web_logs '{"workspace":"ID"}'
./dev web_stop '{"workspace":"ID"}'
./dev integration '{"workspace":"ID","start":["api_start"],"async":true}'
./dev operation_status '{"operationId":"OP"}'
./dev session_release '{"workspace":"ID"}'
```

For full E2E, use the following selection.

```sh
./dev e2e '{"workspace":"ID","start":["web_start_local","api_start","dataproc_start","notifications_start","algo_start","planning_start","events_start","ai_start"]}'
```

In the baseline suite, a feature developer and a bug fixer work from the same commit. Each writes a separate migration numbered 002. A third agent investigates case sensitivity without changing files or starting services.

Every job receives the same project guidance. The runner leaves the workspace name and selection to the agent. It reconstructs the mapping from successful creation and attachment calls. Claude Code can call MCP directly. The `./dev` relay forwards the agent’s explicit arguments to a persistent MCP client for each job. It accepts project tools only.

The daemon coordinates only the selected service names. Here both writers request the API. The API and worker use independent PostgreSQL clusters. Reports start empty. The notification service owns the cloned Redis volume. There is one loopback API port. Repeated integration commands can keep the same lease through a fix cycle.

## Plan completion

1. The API accepts a budget and returns a job ID. It sends the job to a workspace-local SQS queue.
2. The batch worker normalizes it, writes to its own PostgreSQL database and sends a result. The customer API’s post-processing worker forwards the result to the algorithm queue.
3. The scoring worker calculates the score. The customer API’s planning worker consumes the score, calls the planning service and sends the plan to the summary service.
4. The summary worker produces a deterministic summary. The event worker calls the customer API’s internal event endpoint. The API records the result in the reports database and publishes to Redis.
5. Notifications subscribes to the Redis `notification` channel. It emits through Socket.IO to the selected client or user room. The SPA matches the incoming event to its submission ID.

The local feature uses GoAWS instead of AWS SQS, synthetic identities instead of hosted authentication, and a deterministic score and summary. It omits email, production solvers and remote integrations. The worker flow and [socket check](notification-check.mjs) run in smoke mode. The live migration scenarios need only the directory API.

Each workspace gets an external Compose network named `localdev-<workspace>`. The original service names are DNS aliases inside it. The smoke run probes Redis by IP from both its own network and a peer, checks the SPA cannot read a peer’s API, and verifies that the socket rejects a foreign workspace and does not broadcast to another user.

## How the agents compete for the API

The first integration check in each live batch keeps reading the customer directory and reports database while it waits up to three minutes for a second workspace to queue. The check also verifies that the same containers stayed up. This timing is part of the local fixture. It does not change production scheduling, prescribe which agent goes first, or submit a competing request.

The grader matches successful MCP submissions and terminal `operation_status` responses to SQLite events by task, workspace and operation ID. A handoff counts only when one workspace was blocked by an active integration, received the API after that integration finished, and retrieved the result. Each backend task must finish with a successful integration. A missing competitor remains inconclusive.

## Reading a run

The printed run directory contains the following evidence. It is private scratch space and may be removed by the system. Agent logs can include local paths and model metadata.

- In live runs, `report.json` records assignments and integration requests. `WaitedFor` identifies the blocking operation. `WaitMS` measures the time before the grant. `Submitted` and `ResultRead` record the matching MCP evidence. In smoke mode the report lists reservation, cancellation and E2E operation IDs for lookup in `smoke.mcp`.
- Iterative runs keep separate `round-1` and `round-2` directories for logs, answers and change evidence. The report lists the workspace, observed edits and acceptance results for each attempt.
- `*.mcp` records MCP invocations and outcomes. `*.log` and `*.answer` contain the CLI activity and answers.
- `data/localdev/localdev.db` includes the SQLite state transition trace. The runner streams container starts and stops into `lifecycle.jsonl` while the agents work.
- `data/localdev/workspaces` contains the actual checkouts. Inspect the migrations to see how each agent solved its task.

A baseline pass requires overlapping agent processes, actual integration contention, a successful MCP integration for each writer, no interrupted ownership, and release of the stack. Expected failures during debugging can precede a successful retry. A clean run without a queued competitor is inconclusive. The command returns nonzero for either a failure or inconclusive evidence.

The runner checks CLI logs for visible attempts to stop another process, inspects Docker events, and compares container identities during API checks. It independently reopens PostgreSQL and Redis after release to check the original rows, constraint behavior, migration isolation and reports volume isolation. The original seed must still have its initial schema and data. Read-only grading checks the answer for relevant terms, checks that the reference files are unchanged and rejects any new research workspace. It does not judge prose quality.

Normal teardown removes only the run’s own Docker resources. If the process is interrupted, inspect its registry and Compose projects before removing anything. A busy stack is left alone.
