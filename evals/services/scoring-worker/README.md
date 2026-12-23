# Scoring worker

Consume the `algo` queue, square the normalized amount and send the result to `planning-results`. The worker has no HTTP port.

Use `algo_start` and `algo_test` for this service alone. Inspect it with `algo_status` or `algo_logs` and release it with `algo_stop`.

The Go entry point is in [cmd/worker](cmd/worker). [Compose](compose.yaml) loads the selected checkout’s `solver/local.env`.
