// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { execFileSync } from "node:child_process";

import { type Browser, chromium, type Page, webkit } from "playwright";

export type Engine = "chromium" | "webkit";

/** A page and the CPU time that it has used. */
export interface Session {
  browser: Browser;
  page: Page;
  /**
   * @returns CPU milliseconds since the page opened: of the main thread in Chromium,
   * and of every thread of the page's process in WebKit.
   */
  cpu: () => Promise<number>;
}

const VIEWPORT = { width: 1600, height: 1000 };
const SPIN = 700;

const readTime = (time: string): number =>
  time.split(":").reduce((total, part) => total * 60 + Number(part), 0) * 1000;

/** @returns the CPU milliseconds of each WebKit page process on the machine. */
const readProcesses = (): Map<string, number> =>
  new Map(
    execFileSync("ps", ["-Ao", "pid=,time=,comm="], { encoding: "utf8" })
      .split("\n")
      .filter((line) => line.includes("WebKit.WebContent"))
      .map((line) => {
        const [pid, time] = line.trim().split(/\s+/);
        return [pid, readTime(time)];
      }),
  );

const openChromium = async (): Promise<Session> => {
  const browser = await chromium.launch();
  const page = await browser.newPage({ viewport: VIEWPORT });
  const session = await page.context().newCDPSession(page);
  await session.send("Performance.enable", { timeDomain: "threadTicks" });
  const cpu = async () => {
    const { metrics } = await session.send("Performance.getMetrics");
    return 1000 * (metrics.find(({ name }) => name === "TaskDuration")?.value ?? NaN);
  };
  return { browser, page, cpu };
};

// WebKit reports no CPU time and does not name its page process. The process is the new
// one that works while the page spins.
const openWebKit = async (): Promise<Session> => {
  if (process.platform !== "darwin")
    throw new Error("the WebKit benchmark reads CPU time from ps on macOS only");
  const old = readProcesses();
  const browser = await webkit.launch();
  const page = await browser.newPage({ viewport: VIEWPORT });
  const before = readProcesses();
  await page.evaluate((spin) => {
    const start = performance.now();
    while (performance.now() - start < spin);
  }, SPIN);
  const [found] = [...readProcesses()]
    .filter(([pid]) => !old.has(pid))
    .map(([pid, time]) => ({ pid, spent: time - (before.get(pid) ?? 0) }))
    .sort((a, b) => b.spent - a.spent);
  if (found == null || found.spent < SPIN / 2)
    throw new Error("found no WebKit process for the page");
  const cpu = async () => {
    const time = readProcesses().get(found.pid);
    if (time == null) throw new Error("the WebKit page process ended");
    return time;
  };
  return { browser, page, cpu };
};

export const openSession = async (engine: Engine): Promise<Session> =>
  engine === "chromium" ? await openChromium() : await openWebKit();
