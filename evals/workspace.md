# Local customer and planning services

Each subdirectory mirrors a separate repository. Inspect files directly for read-only research. For edits call workspace_create with a descriptive name, or workspace_attach with the existing workspace ID for follow-ups. Save the returned ID and pass it as workspace for each subsequent tool. Create worktrees with worktree_create for the affected repositories. For customer schema changes use repository `api` (customer-api). Edit only the returned checkout and leave your changes uncommitted. The migration runner records each migration automatically.

Choose the service tools for the user’s task from catalog. Start only the services you need. You can call individual start tools or submit a list of start tool names in the `start` argument of a test. No dependencies are inferred. For customer changes, use `integration` with api_start to verify the migration and directory. For budget import changes select api_start and dataproc_start together with `integration` so the API and worker are both built. Run the Go regression tests with `api_unit_test` and `dataproc_unit_test` for each checkout you edit. These tools work even while someone else owns the services. Use `t.TempDir()` or the provided `TMPDIR` for test files. For UI changes choose web_start_local or web_start_staging and run web_test. Release the web session immediately after verification. The local web_test tool is the available frontend check. Browser automation and unrelated MCP servers are unavailable in this headless environment. Use only the project’s tools. After editing a service, include its start tool again so Compose rebuilds it.

Use native localdev MCP tools if connected. Otherwise use `./dev` from the starting directory, which relays calls to a persistent MCP connection. Stay on the same connection. Replace ID with the returned workspace ID. For integration runs submit with async true and poll operation_status until succeeded or failed, then fix failures and repeat.

```sh
./dev workspace_create '{"name":"Customer updates"}'
./dev worktree_create '{"workspace":"ID","repository":"api"}'
./dev integration '{"workspace":"ID","start":["api_start"],"async":true}'
./dev operation_status '{"workspace":"ID","operationId":"OP"}'
./dev session_release '{"workspace":"ID"}'
```

Reuse the current workspace on follow-ups. The reference files do not include your edits. When retrying against unchanged running services you can omit the start list. Release your own session after verification. Never stop another workspace, run Docker directly, use remote services or push.
