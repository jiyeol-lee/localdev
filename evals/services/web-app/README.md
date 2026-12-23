# Web app

Run `yarn start` here to serve the SPA on loopback. The local evaluation uses Yarn and Vite 8 on PATH. With a local installation of Vite, Yarn also resolves it from node_modules.

The page starts without an API. Install the dependencies from package.json for direct development. Use **Submit plan** to listen for an asynchronous notification over Socket.IO. Use **Load customers** to fetch records and filter them by email. The browser calls the Vite proxy at /api/customers. Local requests include the workspace ID, and the fixture API rejects requests sent from a different workspace.

| Tool | When to use it |
| --- | --- |
| web_start_local | Start Yarn with the local API target. Start api_start separately when needed. |
| web_start_staging | Start Yarn with the staging target. The default fixture is offline. |
| web_status | Check which workspace and target the server reports. |
| web_logs | Read Yarn and Vite output. |
| web_stop | Check the configured listener’s PID and workspace before terminating it. |

The two start tools share one service name. Switching modes in your own workspace replaces the previous web process. Another workspace waits for web to be released.

`config/web.env` holds PORT, LOCAL_API_URL and STAGING_API_URL. The worktree hook copies ignored settings without overwriting existing ones. A direct start defaults to port 18430, local API port 18945 and an offline staging fixture.
