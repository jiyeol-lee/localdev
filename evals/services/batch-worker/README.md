# Batch normalization

Consume SQS jobs from `dataproc`, normalize the amount, write a batch to PostgreSQL and send the result to `dataproc-results`. The worker has no HTTP port.

Use `dataproc_start` and `dataproc_test` for this service alone. Inspect it with `dataproc_status` or `dataproc_logs` and release it with `dataproc_stop`.

The Go entry point is in [cmd/worker](cmd/worker). [Compose](compose.yaml) loads the selected checkout’s `src/.env`.
