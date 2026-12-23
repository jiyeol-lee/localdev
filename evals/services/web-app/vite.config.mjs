import { readFileSync, existsSync } from "node:fs"

const file = "config/web.env"
const env = existsSync(file) ? Object.fromEntries(
  readFileSync(file, "utf8").trim().split(/\r?\n/).filter(line => line.includes("=")).map(line => {
    const index = line.indexOf("=")
    return [line.slice(0, index), line.slice(index + 1)]
  })
) : {}
const workspace = process.env.LOCALDEV_WORKSPACE_ID || "manual"
const mode = process.env.WEB_TARGET || "local"
const target = mode === "staging" ? env.STAGING_API_URL || "fixture" : env.LOCAL_API_URL || "http://127.0.0.1:18945"

export default {
  cacheDir: process.env.LOCALDEV_ARTIFACTS || "node_modules/.vite",
  server: {
    port: Number(env.PORT || 18430),
    proxy: target === "fixture" ? {} : {
      "/api": {
        target,
        changeOrigin: true,
        rewrite: path => path.slice(4),
        headers: mode === "local" ? { "X-Localdev-Workspace": workspace } : {}
      }
    }
  },
  plugins: [{
    name: "localdev-target",
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        if (req.url === "/_localdev") {
          res.setHeader("Content-Type", "application/json")
          return res.end(JSON.stringify({ workspace, pid: process.pid, mode }))
        }
        if (target === "fixture" && req.url === "/api/customers") {
          res.setHeader("Content-Type", "application/json")
          return res.end(JSON.stringify([{ id: 1, email: "staging@example.org" }]))
        }
        next()
      })
    }
  }]
}
