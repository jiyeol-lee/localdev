import { io } from "socket.io-client"
import assert from "node:assert/strict"

const workspace = process.env.LOCALDEV_WORKSPACE_ID
const connect = (user, id = workspace) => io("http://127.0.0.1:18433", {
  transports: ["websocket"], query: { client: 1, user }, auth: { workspace: id },
  forceNew: true, reconnection: false
})
const waitFor = (socket, event) => new Promise((resolve, reject) => {
  const timer = setTimeout(() => reject(Error("timeout waiting for " + event)), 20000)
  socket.once(event, value => { clearTimeout(timer); resolve(value) })
})
const [owner, other, foreign] = [connect(1), connect(2), connect(1, "other")]
try {
  const [, , denied] = await Promise.all([waitFor(owner, "ready"), waitFor(other, "ready"), waitFor(foreign, "connect_error")])
  assert.equal(denied.message, "foreign workspace")
  if (process.argv[2] !== "connect") {
    const leaks = []
    other.on("notification", msg => leaks.push(msg))
    const incoming = waitFor(owner, "notification")
    const response = await fetch("http://127.0.0.1:18945/plans", {
      method: "POST", headers: { "Content-Type": "application/json", "X-Localdev-Workspace": workspace },
      body: JSON.stringify({budget: " 4 "})
    })
    assert.equal(response.ok, true, "submission failed")
    const accepted = await response.json()
    assert.ok(accepted.id)
    assert.equal(accepted.plan, undefined)
    const result = await incoming
    assert.equal(result.id, accepted.id)
    assert.equal(result.plan, "plan-16")
    assert.equal(result.summary, "Local forecast for plan-16 with budget 4")
    assert.equal(result.event, "plan.created/plan-16")
    await Bun.sleep(150)
    assert.equal(leaks.length, 0)
    console.log(JSON.stringify(result))
  }
  console.log("Socket.IO room and workspace checks passed")
} finally {
  for (const socket of [owner,other,foreign]) socket.disconnect()
}
