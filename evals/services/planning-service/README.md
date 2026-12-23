# Planning

`POST /pre-processing-aggregation` — Convert a positive model score into a plan ID. Plan records start empty in each workspace.

Use `planning_start` and `planning_test` for this service alone. Inspect it with `planning_status` or `planning_logs` and release it with `planning_stop`.

The Go entry point is in [cmd/server](cmd/server). [Compose](compose.yaml) loads the selected checkout’s `.env`.
