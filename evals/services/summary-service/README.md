# Forecast summaries

`POST /summary` — Submit a job to the `ai` queue. The separate worker generates a forecast string from a plan and its amount and enqueues the completion event. No external model is called.

Use `ai_start` and `ai_test` for this service alone. Inspect it with `ai_status` or `ai_logs` and release it with `ai_stop`.

The Go entry point is in [cmd/server](cmd/server). [Compose](compose.yaml) loads the selected checkout’s `src/.env`.
