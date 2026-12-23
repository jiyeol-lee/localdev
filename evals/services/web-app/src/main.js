import { customers } from "./api.js"

const status = document.querySelector("[role=status]")
const filter = document.querySelector("input")
const list = document.querySelector("ul")
const form = document.querySelector("form")
const button = form.querySelector("button")
let rows = []

function render() {
  const visible = rows.filter(row => row.email.toLowerCase().includes(filter.value.trim().toLowerCase()))
  list.replaceChildren(...visible.map(row => {
    const item = document.createElement("li")
    item.textContent = row.email
    const phone = document.createElement("span")
    phone.textContent = row.phone || "No phone number"
    item.append(phone)
    return item
  }))
  status.textContent = visible.length + " of " + rows.length + " customers"
}

filter.addEventListener("input", render)
form.addEventListener("submit", async event => {
  event.preventDefault()
  button.disabled = true
  status.textContent = "Loading customers…"
  try {
    rows = await customers()
    render()
    button.textContent = "Refresh"
  } catch (error) {
    status.textContent = error.message
  } finally {
    button.disabled = false
  }
})
const { mode, workspace } = await fetch("/_localdev").then(r => r.json())
document.querySelector("#target").textContent = mode + " API"

if (mode === "local") {
  document.querySelector("#plans").hidden = false
  const plan = document.querySelector("#submit-plan")
  const message = value => { document.querySelector("#notification").textContent = value }
  let socket
  plan.addEventListener("submit", async event => {
    event.preventDefault()
    socket?.disconnect()
    const { connect } = await import("./notifications.js")
    message("Connecting…")
    socket = connect(workspace, message, async () => {
      try {
        const response = await fetch("/api/plans", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ budget: plan.querySelector("input").value })
        })
        if (!response.ok) throw Error("Plan submission failed")
        message("Plan submitted. Waiting for a notification…")
        return (await response.json()).id
      } catch (error) {
        message(error.message)
      }
    })
  })
}
