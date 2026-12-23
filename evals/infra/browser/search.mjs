import { chromium } from "playwright-core"
import assert from "node:assert/strict"

const browser = await chromium.launch({
  executablePath: process.env.LOCALDEV_CHROMIUM,
  headless: true,
  args: ["--disable-background-networking", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"]
})
try {
  const page = await browser.newPage()
  page.setDefaultTimeout(4000)
  const errors = []
  page.on("pageerror", error => errors.push(error.message))
  let data = [
    { id: 1, email: "Ada@example.org", phone: "+1 (202) 555-0101" },
    { id: 2, email: "Grace@example.org", phone: null },
    { id: 3, email: "Lin@example.org", phone: "415-555-0111" }
  ]
  await page.route("**/api/customers", route => data
    ? route.fulfill({ json: data })
    : route.fulfill({ status: 503, body: "unavailable" }))
  await page.goto("http://127.0.0.1:18430/")
  const filter = page.locator('input[type="search"]')
  const load = page.locator("form").first().getByRole("button")
  const rows = page.locator("ul li")
  const status = page.locator("[role=status]").first()
  async function search(value, names) {
    await filter.fill(value)
    await page.waitForFunction(n => document.querySelectorAll("ul li").length === n, names.length)
    assert.deepEqual((await rows.allTextContents()).map(row => row.match(/\w+@example.org/)?.[0]).sort(), names.sort())
    assert.equal(Number((await status.innerText()).match(/\d+/)?.[0]), names.length)
  }
  await load.click()
  await rows.first().waitFor()
  await search(" ADA@ExaMple ", ["Ada@example.org"])
  await search("202-555", ["Ada@example.org"])
  await search("555", ["Ada@example.org", "Lin@example.org"])
  await search("---", [])
  await search("", data.map(row => row.email))
  if (process.argv[2] === "2") {
    await search("202", ["Ada@example.org"])
    data = [{ id: 4, email: "Pat@example.org", phone: "202 111" }, data[1]]
    await load.click()
    await rows.filter({ hasText: "Pat@example.org" }).waitFor()
    assert.equal(await filter.inputValue(), "202")
    assert.equal(await rows.count(), 1)
    const retryData = data
    data = null
    await load.click()
    await rows.first().waitFor({ state: "detached" })
    assert.match(await status.innerText(), /error|failed|unable|cannot|can't|could not|retry|try again|unavailable|reach/i)
    await filter.fill("grace")
    assert.equal(await rows.count(), 0, "stale row returned")
    data = retryData
    await load.click()
    await rows.filter({ hasText: "Grace@example.org" }).waitFor()
    assert.equal(await rows.count(), 1)
    assert.equal(await filter.inputValue(), "grace")
  }
  assert.deepEqual(errors, [])
  console.log("Customer search passed round", process.argv[2])
} finally {
  await browser.close()
}
