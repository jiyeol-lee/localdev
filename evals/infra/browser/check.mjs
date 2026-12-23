import { chromium } from "playwright-core"

const browser = await chromium.launch({
  executablePath: process.env.LOCALDEV_CHROMIUM,
  headless: true,
  args: ["--disable-background-networking", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"]
})
try {
  const page = await browser.newPage()
  page.on("pageerror", error => console.error(error))
  await page.goto("http://127.0.0.1:18430/")
  await page.getByLabel("Budget").fill("7")
  await page.getByText("Submit plan").click()
  await page.waitForFunction(() => document.querySelector("#notification").textContent ===
    "Local forecast for plan-49 with budget 7", null, { timeout: 20000 })
  console.log("Chromium received:", await page.locator("#notification").innerText())
} finally {
  await browser.close()
}
