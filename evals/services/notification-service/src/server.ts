import { Server } from "socket.io"
import { Server as Engine } from "@socket.io/bun-engine"
import { Redis } from "ioredis"
import { appendFileSync } from "node:fs"

const io = new Server()
const engine = new Engine({ path: "/socket.io/" })
io.bind(engine)
io.use((socket, next) => {
  const { client, user } = socket.handshake.query
  if (socket.handshake.auth.workspace !== process.env.LOCALDEV_WORKSPACE_ID) {
    return next(new Error("foreign workspace"))
  }
  if (!client || !user) return next(new Error("missing local identity"))
  next()
})
io.on("connection", socket => {
  const { client, user } = socket.handshake.query
  socket.join([`client/${client}`, `user:${client}:${user}`, `user:${user}`])
  socket.emit("ready")
})

const redis = new Redis(process.env.REDIS_URL)
redis.on("message", (_, payload) => {
  const event = JSON.parse(payload)
  const room = event.scope === "user_global" ? `user:${event.user_id}`
    : event.scope === "user" ? `user:${event.client}:${event.user_id}` : `client/${event.client}`
  appendFileSync("/data/records", payload + "\n")
  io.to(room).emit("notification", event)
})
await redis.subscribe("notification")
Bun.serve({ port: Number(process.env.PORT), ...engine.handler() })
console.log("Listening for notification events")
