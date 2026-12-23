# Plan events

Consume the `events` queue and send a PUT to the customer API’s internal event endpoint. The worker has no HTTP port.

Use `events_start` and `events_test` for this service alone. Inspect it with `events_status` or `events_logs` and release it with `events_stop`.

The Go entry point is in [cmd/worker](cmd/worker). [Compose](compose.yaml) loads the selected checkout’s `.env`.
