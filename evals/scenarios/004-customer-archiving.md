# Hide archived customers

Support needs to hide former customers without deleting them. Add a nullable PostgreSQL timestamp with time zone named `archived_at`. Existing customers should remain active. GET /customers should omit archived rows by default and return everyone when `include_archived=true`. Keep the original email spelling and order by ID. Return an empty JSON array if nobody matches.

Add regression tests, run them, and verify the migration and API against the local directory.

## Follow-up

Support now needs an archive-only view. Please add `status=archived`, `status=active` and `status=all` to the same endpoint. If status is present it wins over include_archived. Unknown status values should give HTTP 400. Existing callers must keep working, and an empty archive must return an array. Extend the tests and verify the running API again using the same data.
