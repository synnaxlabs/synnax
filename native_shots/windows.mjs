// Pictures the Windows dropdown on pretend data, in Chromium as Windows draws it.
import { createRequire } from "node:module";
const require = createRequire(process.cwd() + "/package.json");
const { chromium } = require("playwright");
const browser = await chromium.launch();
for (const colorScheme of ["dark", "light"]) {
  const page = await browser.newPage({ colorScheme, deviceScaleFactor: 2, viewport: { width: 280, height: 560 } });
  for (const q of ["condition=running", "scene=idle", "scene=update_waiting", "condition=held", "condition=failed"]) {
    await page.goto(`http://127.0.0.1:5180/?platform=windows&${q}#panel`);
    await page.reload(); await page.waitForSelector("[role=menu]"); await page.waitForTimeout(700);
    await page.locator("[role=menu]").first().screenshot({ path: `../native_shots/shots/win-${colorScheme}-${q.split("=")[1]}.png` });
  }
}
await browser.close();
