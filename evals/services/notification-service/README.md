# Plan notifications

The [Socket.IO service](src/server.ts) subscribes to Redis channel `notification`. Local clients supply a workspace ID plus client and user identifiers. A subscription joins the client, user and global user rooms. This fixture uses synthetic identities and does not implement production authentication.

Run `notifications_start`, `notifications_status`, `notifications_logs` or `notifications_stop` as needed. `notifications_test` checks socket connection and rejection of an unrelated workspace. `inbox` reports the Redis subscriber count. The full pipeline verifies delivery and filtering.
