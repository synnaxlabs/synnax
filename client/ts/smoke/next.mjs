// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Checks the Next.js app that next.sh built in argv[2]: the browser chunks hold no
// Undici, a route handler runs the client on the server, and a client component runs it
// in Chromium.

import { spawn } from "node:child_process";
import { readdir, readFile } from "node:fs/promises";
import { createServer } from "node:net";
import { join } from "node:path";

import { chromium } from "playwright";

const root = process.argv[2];

const statics = join(root, ".next", "static");
for (const file of await readdir(statics, { recursive: true }))
  if (
    file.endsWith(".js") &&
    (await readFile(join(statics, file), "utf8")).includes("undici")
  )
    throw new Error(`The browser chunk ${file} holds Undici`);

const freePort = async () => {
  const server = createServer();
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address();
  await new Promise((resolve) => server.close(resolve));
  return port;
};

const closed = await freePort();
const port = await freePort();
const next = spawn(
  join(root, "node_modules", ".bin", "next"),
  ["start", "--hostname", "127.0.0.1", "--port", String(port)],
  { cwd: root, stdio: "inherit" },
);
const origin = `http://127.0.0.1:${port}`;
try {
  const deadline = Date.now() + 30_000;
  for (;;) {
    const res = await fetch(origin).catch(() => null);
    if (res?.ok) break;
    if (Date.now() > deadline) throw new Error("Next.js did not start");
    await new Promise((resolve) => setTimeout(resolve, 200));
  }
  const res = await fetch(`${origin}/api/check?port=${closed}`);
  if (!res.ok) throw new Error(`The route handler failed with ${res.status}`);
  console.log("route handler: ok");
  const browser = await chromium.launch();
  try {
    const tab = await browser.newPage();
    await tab.goto(`${origin}/?port=${closed}`);
    await tab.waitForFunction(
      () => document.querySelector("#client")?.textContent !== "running",
    );
    const result = await tab.locator("#client").textContent();
    if (result !== "ok") throw new Error(`The client component failed: ${result}`);
    console.log("client component: ok");
  } finally {
    await browser.close();
  }
} finally {
  next.kill();
}
