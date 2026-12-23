import { io } from "socket.io-client"

export function connect(workspace, message, onReady) {
  const socket = io("http://127.0.0.1:18433", {
    transports: ["websocket"],
    query: {client: 1, user: 1},
    auth: {workspace},
    reconnection: false
  })
  socket.on("connect_error", () => message("Start notifications for this workspace to submit plans."))
  let id
  const pending = []
  function deliver(job) {
    if (job.id !== id) return
    message(job.summary)
    socket.disconnect()
  }
  socket.on("notification", job => {
    if (id) deliver(job)
    else pending.push(job)
  })
  socket.on("ready", async () => {
    id = await onReady()
    if (!id) socket.disconnect()
    else pending.forEach(deliver)
  })
  return socket
}
