// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Compares the render cost of two builds of Pluto in a real browser. The head arm is
// this checkout, and the base arm is a commit that contains the bench. With --aa, the
// driver serves the head under both names and records the host's noise floor, which a
// comparison needs.
//
//   pnpm --filter @synnaxlabs/pluto bench:browser --aa
//   pnpm --filter @synnaxlabs/pluto bench:browser --base main
//
// Options: --pairs <n> (20), --cases live:10,values, --renderers gpu,software,webkit,
// and --max-load <percent> (Windows, 20).

import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import type { AddressInfo } from "node:net";
import os from "node:os";
import path from "node:path";
import { setTimeout } from "node:timers/promises";
import { parseArgs } from "node:util";

import { type Browser, type CDPSession, chromium, type Page, webkit } from "playwright";

import type { render } from "@/vis/render";

import { type FloorKey, readFloors, writeFloors } from "./floors";
import { createHost, type Host, type HostState } from "./hosts";
import {
  type Case,
  CASE_NAMES,
  caseLabel,
  LINE_COUNTS,
  parseCase,
  PLOT_CASES,
  queryOf,
} from "./page/cases";
import type { RendererInfo } from "./page/protocol";
import {
  type AACheck,
  type Arm,
  checkAA,
  compare,
  type Comparison,
  createRandom,
  FLOOR_LIMIT,
  type Floors,
  median,
  pairOrder,
  quantile,
  type Random,
} from "./stats";
import { TRACE_CATEGORIES, type TraceEvent, workerCPU } from "./trace";

const BENCH = import.meta.dirname;
const PLUTO = path.resolve(BENCH, "..");
const ROOT = path.resolve(PLUTO, "..");
const CACHE = path.join(BENCH, ".cache");
const RESULTS = path.join(BENCH, "results");
const FLOORS = path.join(RESULTS, "floors.json");
// Both arms build the head's page, so they measure the same cases the same way.
const PAGE_DIR = "bench/page";
const PAGE_CONFIG = "bench/vite.config.ts";
const PAGE_FILES = [PAGE_DIR, PAGE_CONFIG];

const WARM_MS = 2000;
const MEASURE_MS = 5000;
const LOAD_TIMEOUT_MS = 60_000;
const QUIET_MS = 100;
const POLL_MS = 25;
const STORM_SETTLE_MS = 500;
const MOVES = 50;
const STORM_STEPS = 300;
const PAN_STEPS = 60;
// The time from one pan event to the next. A driver that waits for the page to answer
// each event sends them as fast as the page answers, so a faster arm gets more input.
const PAN_STEP_MS = 2;
// A drag is a press, its steps, and a release.
const PAN_DRAGS = Math.floor(MEASURE_MS / ((PAN_STEPS + 2) * PAN_STEP_MS));
// How far the pan driver can fall behind its pace before it warns. A host timer coarser
// than the pace shows as a lag of about one timer step.
const PAN_LAG_MS = (PAN_STEPS * PAN_STEP_MS) / 10;
// Raise it when a change to a case's input or to a measure makes older floors wrong.
const BENCH_VERSION = 2;
// The share of a case's measure window that the traced window drives.
const TRACE_SHARE = 0.3;
// The user timing mark at each end of the traced window.
const TRACE_MARK = "bench:trace";
const TRIES = 3;
const START_VALUE = 7401;
const VIEWPORT = { width: 1100, height: 600 };
// The plot's drawing area inside its axes, in page pixels.
const AREA = { left: 120, right: 950, top: 40, bottom: 420 };
// The drawing area of the first plot of the contend case, which has the tooltip.
const CONTEND_AREA = { left: 135, right: 190, top: 50, bottom: 150 };
// How long the contend case and the traced window wait after each move.
const MOVE_WAIT_MS = 100;

const sh = (cmd: string, args: string[], cwd: string): string =>
  execFileSync(cmd, args, {
    cwd,
    encoding: "utf8",
    stdio: ["ignore", "pipe", "inherit"],
  });

// When pnpm runs the driver, npm_execpath names the pnpm program, which starts with no
// shell. On Windows, the pnpm on the PATH is a .cmd file that needs a shell, and
// cmd.exe reads the ^ of a turbo filter as an escape.
const PNPM = process.env.npm_execpath ?? "pnpm";

const pnpm = (args: string[], cwd: string): string =>
  /\.[cm]?js$/.test(PNPM)
    ? sh(process.execPath, [PNPM, ...args], cwd)
    : sh(PNPM, args, cwd);

interface Renderer {
  name: string;
  launch: () => Promise<Browser>;
  /** The renderer string that Pluto's WebGL2 context must report. */
  matches: RegExp;
  /**
   * True when the browser speaks CDP, so main-thread time can be read and the worker
   * thread traced.
   */
  cdp: boolean;
}

/** A renderer, with the renderer string that its probe read from Pluto's context. */
interface ProbedRenderer extends Renderer {
  glRenderer: string;
}

const NO_SWIFTSHADER = ["--enable-unsafe-swiftshader"];

const RENDERERS: Partial<Record<NodeJS.Platform, Renderer[]>> = {
  darwin: [
    {
      name: "gpu",
      launch: () =>
        chromium.launch({
          headless: true,
          args: ["--use-angle=metal", "--enable-gpu"],
          ignoreDefaultArgs: NO_SWIFTSHADER,
        }),
      matches: /Metal/,
      cdp: true,
    },
    {
      name: "software",
      launch: () => chromium.launch({ headless: true }),
      matches: /SwiftShader/,
      cdp: true,
    },
    {
      name: "webkit",
      launch: () => webkit.launch({ headless: true }),
      matches: /Apple GPU/,
      cdp: false,
    },
  ],
  win32: [
    {
      name: "gpu",
      launch: () =>
        chromium.launch({
          channel: "msedge",
          headless: true,
          args: ["--disable-software-rasterizer"],
          ignoreDefaultArgs: NO_SWIFTSHADER,
        }),
      matches: /Intel|NVIDIA|AMD|Radeon/,
      cdp: true,
    },
    {
      name: "software",
      launch: () =>
        chromium.launch({
          channel: "msedge",
          headless: true,
          args: ["--disable-gpu"],
          ignoreDefaultArgs: NO_SWIFTSHADER,
        }),
      matches: /Basic Render/,
      cdp: true,
    },
  ],
};

const ALL_CASES: Case[] = CASE_NAMES.flatMap((name) =>
  PLOT_CASES.includes(name)
    ? LINE_COUNTS.map((lines) => ({ name, lines }))
    : [{ name, lines: 1 }],
);

const parseCases = (arg: string | undefined): Case[] =>
  arg == null
    ? ALL_CASES
    : arg.split(",").map((s) => {
        const [name, lines = "1"] = s.split(":");
        return parseCase(`?case=${name}&lines=${lines}`);
      });

const byName = (a: fs.Dirent, b: fs.Dirent): number =>
  a.name < b.name ? -1 : a.name > b.name ? 1 : 0;

const hashPage = (): string => {
  const hash = createHash("sha256");
  const add = (file: string): void => {
    hash.update(path.relative(PLUTO, file)).update(fs.readFileSync(file));
  };
  const walk = (dir: string): void => {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true }).sort(byName)) {
      const child = path.join(dir, entry.name);
      if (entry.isDirectory()) walk(child);
      else add(child);
    }
  };
  walk(path.join(PLUTO, PAGE_DIR));
  add(path.join(PLUTO, PAGE_CONFIG));
  return hash.digest("hex").slice(0, 12);
};

const buildPage = (checkout: string, out: string): void => {
  const turboCache = `--cache-dir=${path.join(ROOT, ".turbo", "cache")}`;
  pnpm(
    ["exec", "turbo", "run", "build", "--filter=@synnaxlabs/pluto^...", turboCache],
    checkout,
  );
  pnpm(
    ["exec", "vite", "build", "--config", "bench/vite.config.ts", "--outDir", out],
    path.join(checkout, "pluto"),
  );
};

const buildHead = (): string => {
  const out = path.join(CACHE, "head");
  buildPage(ROOT, out);
  return out;
};

/** @returns the build of the commit, made in a worktree once and then cached. */
const buildBase = (ref: string): string => {
  const sha = sh("git", ["rev-parse", ref], ROOT).trim().slice(0, 12);
  // The page imports what the bench adds to Pluto and the client. Check before the
  // install, which takes minutes.
  const page = `${sha}:pluto/bench/page`;
  if (spawnSync("git", ["cat-file", "-e", page], { cwd: ROOT }).status !== 0)
    throw new Error(
      `${ref} has no bench: merge the bench into it, and pass that commit`,
    );
  const out = path.join(CACHE, `${sha}-${hashPage()}`);
  if (fs.existsSync(path.join(out, "index.html"))) return out;
  const src = path.join(CACHE, `src-${sha}`);
  // A build that died leaves its worktree, and git will not add one over it.
  if (fs.existsSync(src)) sh("git", ["worktree", "remove", "--force", src], ROOT);
  sh("git", ["worktree", "add", "--detach", "--force", src, sha], ROOT);
  try {
    for (const f of PAGE_FILES) {
      fs.rmSync(path.join(src, "pluto", f), { recursive: true, force: true });
      fs.cpSync(path.join(PLUTO, f), path.join(src, "pluto", f), { recursive: true });
    }
    pnpm(["install", "--frozen-lockfile", "--prefer-offline"], src);
    buildPage(src, out);
  } finally {
    sh("git", ["worktree", "remove", "--force", src], ROOT);
  }
  return out;
};

const TYPES: Record<string, string> = {
  ".html": "text/html",
  ".js": "text/javascript",
  ".css": "text/css",
  ".json": "application/json",
  ".wasm": "application/wasm",
  ".svg": "image/svg+xml",
  ".woff2": "font/woff2",
  ".ttf": "font/ttf",
  ".png": "image/png",
};

/**
 * Serves each arm's build under its name. Cross-origin isolation gives the page and the
 * worker 5 µs timers in place of 100 µs.
 */
const serve = async (arms: Record<Arm, string>): Promise<http.Server> => {
  const server = http.createServer((req, res) => {
    const { pathname } = new URL(req.url ?? "/", "http://localhost");
    const [, arm, ...rest] = pathname.split("/");
    const root = arm === "a" || arm === "b" ? arms[arm] : null;
    const file =
      root == null ? null : path.resolve(root, rest.join("/") || "index.html");
    if (
      root == null ||
      file == null ||
      !file.startsWith(root + path.sep) ||
      fs.statSync(file, { throwIfNoEntry: false })?.isFile() !== true
    ) {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, {
      "Content-Type": TYPES[path.extname(file)] ?? "application/octet-stream",
      "Cross-Origin-Opener-Policy": "same-origin",
      "Cross-Origin-Embedder-Policy": "require-corp",
    });
    fs.createReadStream(file).pipe(res);
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  return server;
};

const statsOf = async (page: Page, reset: boolean): Promise<render.StatsReport> => {
  const report = await page.evaluate<render.StatsReport | null>(
    `window.bench.stats(${reset})`,
  );
  if (report == null) throw new Error("the page returned no render stats");
  return report;
};

/** Marks the page's user timing for the trace, then reads and resets the stats. */
const markedStatsOf = async (page: Page): Promise<render.StatsReport> => {
  const report = await page.evaluate<render.StatsReport | null>(
    `(performance.mark("${TRACE_MARK}"), window.bench.stats(true))`,
  );
  if (report == null) throw new Error("the page returned no render stats");
  return report;
};

const messagesOf = (page: Page): Promise<number> =>
  page.evaluate<number>("window.bench.messages");

const metricsOf = async (cdp: CDPSession | null): Promise<Record<string, number>> => {
  if (cdp == null) return {};
  const { metrics } = await cdp.send("Performance.getMetrics");
  return Object.fromEntries(metrics.map((m) => [m.name, m.value]));
};

const until = async (page: Page, expression: string): Promise<void> => {
  const end = Date.now() + LOAD_TIMEOUT_MS;
  while (Date.now() < end) {
    if (await page.evaluate<boolean>(expression)) return;
    await setTimeout(POLL_MS);
  }
  throw new Error(`timed out waiting for ${expression}`);
};

/** Waits until no frame has drawn for {@link QUIET_MS}. */
const quiet = async (page: Page): Promise<void> => {
  let last = -1;
  let since = Date.now();
  while (Date.now() - since < QUIET_MS) {
    const n = await page.evaluate<number>(
      "window.bench.stats(false).then((s) => s.frames.length)",
    );
    if (n !== last) [last, since] = [n, Date.now()];
    await setTimeout(POLL_MS);
  }
};

const pointIn = (random: Random, area = AREA): { x: number; y: number } => ({
  x: area.left + random() * (area.right - area.left),
  y: area.top + random() * (area.bottom - area.top),
});

/**
 * Moves the pointer once at a time and returns the time from each move to the end of
 * the first frame after it that drew a tool, on the page's time origin clock.
 */
const eventToDraw = async (
  page: Page,
  info: RendererInfo,
  random: Random,
  moves: number,
): Promise<number[]> => {
  const first = await page.evaluate<number>("window.bench.moves.length");
  for (let i = 0; i < moves; i++) {
    const { x, y } = pointIn(random);
    await page.mouse.move(x, y);
    await quiet(page);
  }
  const times = (await page.evaluate<number[]>("window.bench.moves")).slice(first);
  const frames = (await statsOf(page, false)).frames
    .filter((f) => f.reasons.includes("tool"))
    .map((f) => ({ start: info.origin + f.start, end: info.origin + f.start + f.cpu }));
  return times.flatMap((t) => {
    const frame = frames.find((f) => f.start >= t);
    return frame == null ? [] : [frame.end - t];
  });
};

/**
 * Moves the pointer a count of times, and waits {@link MOVE_WAIT_MS} after each move.
 * It reads nothing from the page, so the worker does only the page's own work.
 */
const moveAt = async (
  page: Page,
  random: Random,
  area: typeof AREA,
  moves: number,
): Promise<void> => {
  for (let i = 0; i < moves; i++) {
    const { x, y } = pointIn(random, area);
    await page.mouse.move(x, y);
    await setTimeout(MOVE_WAIT_MS);
  }
};

interface Contention {
  /** For each move, the count of frames from the move to the first that drew a tool. */
  frames: number[];
  /** For each move, the time from the move to the end of that frame. */
  delays: number[];
}

/**
 * Moves the pointer over the first plot of the contend case while every plot draws live
 * data, so the tool asks for the same frames as their requests.
 */
const contend = async (
  page: Page,
  info: RendererInfo,
  random: Random,
  moves: number,
): Promise<Contention> => {
  const first = await page.evaluate<number>("window.bench.moves.length");
  await moveAt(page, random, CONTEND_AREA, moves);
  const times = (await page.evaluate<number[]>("window.bench.moves")).slice(first);
  const frames = (await statsOf(page, false)).frames.map((f) => ({
    start: info.origin + f.start,
    end: info.origin + f.start + f.cpu,
    tool: f.reasons.includes("tool"),
  }));
  const result: Contention = { frames: [], delays: [] };
  times.forEach((t) => {
    const after = frames.filter((f) => f.start >= t);
    const i = after.findIndex((f) => f.tool);
    if (i === -1) return;
    result.frames.push(i + 1);
    result.delays.push(after[i].end - t);
  });
  return result;
};

/**
 * Drags the plot with the middle button. It sends one event every
 * {@link PAN_STEP_MS} and does not wait for the page to answer each, as a mouse does.
 * @returns how far the driver fell behind its pace, in milliseconds.
 */
const pan = async (page: Page, random: Random, drags: number): Promise<number> => {
  const sent: Promise<void>[] = [];
  let lag = 0;
  let slot = 0;
  const start = performance.now();
  const send = async (event: () => Promise<void>): Promise<void> => {
    const wait = start + slot++ * PAN_STEP_MS - performance.now();
    if (wait > 0) await setTimeout(wait);
    else lag = Math.max(lag, -wait);
    const answer = event();
    // Promise.all below rethrows a failed event. Until then, the failure must not
    // count as unhandled.
    answer.catch(() => {});
    sent.push(answer);
  };
  let from = pointIn(random);
  await page.mouse.move(from.x, from.y);
  for (let d = 0; d < drags; d++) {
    const to = pointIn(random);
    await send(() => page.mouse.down({ button: "middle" }));
    for (let i = 1; i <= PAN_STEPS; i++) {
      const t = i / PAN_STEPS;
      const [x, y] = [from.x + (to.x - from.x) * t, from.y + (to.y - from.y) * t];
      await send(() => page.mouse.move(x, y));
    }
    await send(() => page.mouse.up({ button: "middle" }));
    from = to;
  }
  await Promise.all(sent);
  return lag;
};

/**
 * Moves the pointer along a path in events sent back to back. Unlike the pan driver,
 * it waits for the page to answer each event: it measures the totals of a fixed burst,
 * not rates, so the pace of the answers does not change its input.
 */
const storm = async (
  page: Page,
  cdp: CDPSession | null,
  random: Random,
): Promise<Record<string, number>> => {
  const from = pointIn(random);
  const to = pointIn(random);
  await page.mouse.move(from.x, from.y);
  await setTimeout(STORM_SETTLE_MS);
  await statsOf(page, true);
  const [m0, t0] = [await messagesOf(page), await metricsOf(cdp)];
  await page.mouse.move(to.x, to.y, { steps: STORM_STEPS });
  await setTimeout(STORM_SETTLE_MS);
  const [m1, t1] = [await messagesOf(page), await metricsOf(cdp)];
  const report = await statsOf(page, true);
  const measures: Record<string, number> = {
    "storm messages": m1 - m0,
    "storm frames": report.frames.length,
  };
  if (cdp != null)
    measures["storm main thread ms"] = (t1.TaskDuration - t0.TaskDuration) * 1000;
  return measures;
};

const sum = (values: number[]): number => values.reduce((a, b) => a + b, 0);

/** @returns the work of every request and of the work outside them, per drawn frame. */
const countsOf = (report: render.StatsReport): Record<string, number> => {
  const all = [...Object.values(report.requests), report.outside];
  const frames = Math.max(report.frames.length, 1);
  const per = (key: "draws" | "uploads" | "bytes" | "created"): number =>
    sum(all.map((r) => r[key])) / frames;
  return {
    "draws per frame": per("draws"),
    "uploads per frame": per("uploads"),
    "bytes per frame": per("bytes"),
    "buffers created per frame": per("created"),
  };
};

/** @returns the CPU time and text draws of each pass over every request, per frame. */
const drawPassesOf = (report: render.StatsReport): Record<string, number> => {
  const frames = Math.max(report.frames.length, 1);
  const totals = new Map<string, { cpu: number; text: number }>();
  for (const r of Object.values(report.requests))
    // A build from before pass stats reports no passes.
    for (const [key, p] of Object.entries(r.passes ?? {})) {
      const t = totals.get(key) ?? { cpu: 0, text: 0 };
      t.cpu += p.cpu;
      t.text += p.text;
      totals.set(key, t);
    }
  const measures: Record<string, number> = {};
  totals.forEach((t, key) => {
    measures[`${key} pass cpu ms per frame`] = t.cpu / frames;
    measures[`${key} pass text per frame`] = t.text / frames;
  });
  return measures;
};

const measuresOf = (
  report: render.StatsReport,
  seconds: number,
): Record<string, number> => {
  const cpu = report.frames.filter((f) => !f.gpuTimed).map((f) => f.cpu);
  const gpu = report.frames.flatMap((f) => (f.gpu == null ? [] : [f.gpu]));
  const measures: Record<string, number> = {
    "frames per s": report.frames.length / seconds,
    "requests per s": sum(report.frames.map((f) => f.requests)) / seconds,
  };
  if (cpu.length > 0) {
    measures["worker cpu ms per frame"] = median(cpu);
    measures["worker cpu ms per frame p95"] = quantile(cpu, 0.95);
  }
  if (gpu.length > 0) measures["gpu ms per frame"] = median(gpu);
  return measures;
};

interface Pass {
  arm: Arm;
  browser: string;
  renderer: string;
  timer: boolean;
  measures: Record<string, number>;
  before: HostState;
  after: HostState;
  /** Why the host check dropped the pass, or null when it counts. */
  dropped: string | null;
  /** How long the pass waited for the host to settle, in milliseconds. */
  waitMs: number;
  /** How long the pass took from launch to close, in milliseconds. */
  passMs: number;
  /** How far the pan driver fell behind its pace, or null for the other cases. */
  lagMs: number | null;
}

type Sample = Pick<Pass, "browser" | "renderer" | "timer" | "measures" | "lagMs">;

interface Driven {
  /** The time from each move to the draw of its tool, in milliseconds. */
  delays: number[];
  /** The count of frames from each move to the first that drew its tool. */
  toolFrames: number[];
  /** How far the pan driver fell behind its pace, or null for the other cases. */
  lagMs: number | null;
}

/**
 * Drives the case for a share of its measure window. The share sets a time, or a count
 * of moves or drags, never a count of frames, so both arms get the same input.
 */
const drive = async (
  page: Page,
  c: Case,
  info: RendererInfo,
  random: Random,
  share: number,
): Promise<Driven> => {
  const driven: Driven = { delays: [], toolFrames: [], lagMs: null };
  const moves = Math.round(MOVES * share);
  if (c.name === "hover") driven.delays = await eventToDraw(page, info, random, moves);
  else if (c.name === "contend")
    ({ frames: driven.toolFrames, delays: driven.delays } = await contend(
      page,
      info,
      random,
      moves,
    ));
  else if (c.name === "pan")
    driven.lagMs = await pan(page, random, Math.round(PAN_DRAGS * share));
  else await setTimeout(MEASURE_MS * share);
  return driven;
};

/**
 * Drives the case for {@link TRACE_SHARE} of its measure window under a Chrome trace.
 * The hover driver reads the page's stats after each move, and each read runs on the
 * worker, so the window moves the pointer at a fixed pace instead.
 * @returns the CPU time of the worker thread per frame drawn in the window.
 */
const tracedWorkerCPU = async (
  browser: Browser,
  page: Page,
  c: Case,
  info: RendererInfo,
  random: Random,
): Promise<number> => {
  await browser.startTracing(page, { categories: TRACE_CATEGORIES });
  await markedStatsOf(page);
  const moves = Math.round(MOVES * TRACE_SHARE);
  if (c.name === "hover") await moveAt(page, random, AREA, moves);
  else if (c.name === "contend") await moveAt(page, random, CONTEND_AREA, moves);
  else await drive(page, c, info, random, TRACE_SHARE);
  const report = await markedStatsOf(page);
  const trace = await browser.stopTracing();
  const { traceEvents } = JSON.parse(trace.toString()) as { traceEvents: TraceEvent[] };
  return workerCPU(traceEvents, TRACE_MARK) / Math.max(report.frames.length, 1);
};

/** One fresh browser, one page, one arm, and one case. */
const measure = async (
  r: ProbedRenderer,
  url: string,
  c: Case,
  random: Random,
): Promise<Sample> => {
  const browser = await r.launch();
  try {
    const page = await browser.newPage({ viewport: VIEWPORT });
    const cdp = r.cdp ? await page.context().newCDPSession(page) : null;
    await cdp?.send("Performance.enable", { timeDomain: "threadTicks" });
    await page.goto(url);
    await until(page, "window.bench?.ready === true && window.bench.renderer != null");
    const info = await page.evaluate<RendererInfo>("window.bench.renderer");
    // The floors are of the probe's GPU, so a pass on another GPU cannot use them.
    if (info.renderer !== r.glRenderer)
      throw new Error(
        `the ${r.name} arm drew with "${info.renderer}", not "${r.glRenderer}"`,
      );
    if (!(await page.evaluate<boolean>("self.crossOriginIsolated")))
      throw new Error("the page is not cross-origin isolated");
    await until(page, "window.bench.stats(false).then((s) => s.frames.length > 0)");
    await setTimeout(WARM_MS);
    await statsOf(page, true);
    const [m0, t0] = [await messagesOf(page), await metricsOf(cdp)];
    const start = performance.now();
    const { delays, toolFrames, lagMs } = await drive(page, c, info, random, 1);
    const seconds = (performance.now() - start) / 1000;
    if (lagMs != null && lagMs > PAN_LAG_MS)
      console.log(
        `  the pan driver fell ${lagMs.toFixed(1)} ms behind its ${PAN_STEP_MS} ms ` +
          "pace, so the arms may not get the same input",
      );
    const [m1, t1] = [await messagesOf(page), await metricsOf(cdp)];
    const report = await statsOf(page, true);
    const measures = {
      ...measuresOf(report, seconds),
      ...countsOf(report),
      ...drawPassesOf(report),
    };
    // The hover case reads the stats between moves, which posts messages of its own.
    if (c.name !== "hover") measures["messages per s"] = (m1 - m0) / seconds;
    if (cdp != null) {
      measures["main thread ms per s"] =
        ((t1.TaskDuration - t0.TaskDuration) * 1000) / seconds;
      measures["heap MB"] = t1.JSHeapUsedSize / 2 ** 20;
    }
    if (delays.length > 0) measures["event to draw ms"] = median(delays);
    if (toolFrames.length > 0) measures["frames to tool draw"] = median(toolFrames);
    if (c.name === "hover") Object.assign(measures, await storm(page, cdp, random));
    // The trace starts after every other measure is read, so it changes none of them.
    if (r.cdp)
      measures["worker thread cpu ms per frame"] = await tracedWorkerCPU(
        browser,
        page,
        c,
        info,
        random,
      );
    return {
      browser: `${browser.browserType().name()} ${browser.version()}`,
      renderer: info.renderer,
      timer: info.timer,
      measures,
      lagMs,
    };
  } finally {
    await browser.close();
  }
};

/** Runs a pass until the host keeps it, at most {@link TRIES} times. */
const keptPass = async (
  host: Host,
  r: ProbedRenderer,
  url: string,
  c: Case,
  arm: Arm,
  pair: number,
): Promise<Pass[]> => {
  const passes: Pass[] = [];
  for (let i = 0; i < TRIES; i++) {
    const waited = Date.now();
    await host.settle();
    const start = Date.now();
    const before = host.read();
    // Both arms of a pair move the pointer to the same points.
    const sample = await measure(r, url, c, createRandom(pair + 1));
    const after = host.read();
    const dropped = host.check(before, after);
    const waitMs = start - waited;
    passes.push({
      arm,
      ...sample,
      before,
      after,
      dropped,
      waitMs,
      passMs: Date.now() - start,
    });
    if (dropped == null) break;
    console.log(`  dropped a pass: ${dropped}`);
  }
  return passes;
};

interface CaseResult {
  renderer: string;
  case: string;
  passes: Pass[];
}

/**
 * Measures each case on each renderer. Each finished case also goes into `into`, so a
 * caller keeps the cases that finished before an error.
 * @returns the results of this call only.
 */
const measureAll = async (
  host: Host,
  port: number,
  renderers: ProbedRenderer[],
  cases: Case[],
  pairs: number,
  into: CaseResult[],
): Promise<CaseResult[]> => {
  const random = createRandom(START_VALUE);
  const results: CaseResult[] = [];
  for (const r of renderers)
    for (const c of cases) {
      const passes: Pass[] = [];
      for (const [pair, order] of pairOrder(pairs, random).entries())
        for (const arm of order) {
          const url = `http://127.0.0.1:${port}/${arm}/${queryOf(c)}`;
          passes.push(...(await keptPass(host, r, url, c, arm, pair)));
        }
      console.log(`${r.name} ${caseLabel(c)}: ${passes.length} passes`);
      const result = { renderer: r.name, case: caseLabel(c), passes };
      results.push(result);
      into.push(result);
    }
  return results;
};

const kept = (result: CaseResult, arm: Arm, pick: (p: Pass) => number | undefined) =>
  result.passes
    .filter((p) => p.arm === arm && p.dropped == null)
    .flatMap((p) => {
      const v = pick(p);
      return v == null || !Number.isFinite(v) ? [] : [v];
    });

interface Row extends Comparison {
  renderer: string;
  case: string;
  measure: string;
  /** The values of the kept passes of each arm. */
  a: number[];
  b: number[];
}

const compareAll = (results: CaseResult[], floors: Record<string, Floors>): Row[] => {
  const random = createRandom(START_VALUE);
  const rows: Row[] = [];
  for (const result of results) {
    const keys = new Set(result.passes.flatMap((p) => Object.keys(p.measures)));
    for (const key of keys) {
      const a = kept(result, "a", (p) => p.measures[key]);
      const b = kept(result, "b", (p) => p.measures[key]);
      if (a.length < 2 || b.length < 2) continue;
      // A measure that no A/A check compared has no known noise, so it gets no verdict.
      const floor = floors[result.renderer]?.[result.case]?.[key] ?? Infinity;
      rows.push({
        renderer: result.renderer,
        case: result.case,
        measure: key,
        a,
        b,
        ...compare(a, b, floor, random),
      });
    }
  }
  return rows;
};

/** An A/A check of this run. */
interface AARun extends FloorKey {
  date: string;
  check: AACheck;
}

/** @returns true when the floors hold a floor of every one of the cases. */
const covers = (floors: Floors, cases: Case[]): boolean =>
  cases.every((c) => floors[caseLabel(c)] != null);

const resultName = (): string =>
  path.join(RESULTS, new Date().toISOString().replace(/[:.]/g, "-"));

interface Probe {
  browser: string;
  glRenderer: string;
}

/**
 * Loads the page once in the renderer's browser.
 * @returns the browser's version and the renderer string of Pluto's context.
 * @throws if the renderer string does not match the renderer.
 */
const probe = async (r: Renderer, url: string): Promise<Probe> => {
  const browser = await r.launch();
  try {
    const page = await browser.newPage({ viewport: VIEWPORT });
    await page.goto(url);
    await until(page, "window.bench?.renderer != null");
    const info = await page.evaluate<RendererInfo>("window.bench.renderer");
    if (!r.matches.test(info.renderer))
      throw new Error(`the ${r.name} arm drew with "${info.renderer}"`);
    return {
      browser: `${browser.browserType().name()} ${browser.version()}`,
      glRenderer: info.renderer,
    };
  } finally {
    await browser.close();
  }
};

// The largest floor of each measure and the case it came from.
const floorsOf = ({ floors }: AACheck): string => {
  const largest: Record<string, { floor: number; case: string }> = {};
  for (const [c, measures] of Object.entries(floors))
    for (const [m, floor] of Object.entries(measures))
      if (floor >= (largest[m]?.floor ?? 0)) largest[m] = { floor, case: c };
  return Object.entries(largest)
    .map(([m, { floor, case: c }]) => `${m} ${(floor * 100).toFixed(1)}% (${c})`)
    .join(", ");
};

const fmt = (v: number): string =>
  Math.abs(v) >= 100 ? v.toFixed(0) : v.toPrecision(3);

const verdictOf = (r: Row): string => {
  const floor = `floor ${(r.floor * 100).toFixed(1)}%`;
  if (r.verdict === "floor over the bar")
    return `floor over the bar: no verdict (${floor})`;
  return r.floor > FLOOR_LIMIT ? `${r.verdict} (${floor})` : r.verdict;
};

const report = (rows: Row[]): string[] =>
  rows.map(
    (r) =>
      `${r.renderer} | ${r.case} | ${r.measure} | ${fmt(r.medianA)} -> ` +
      `${fmt(r.medianB)} | ratio ${r.ratio.toFixed(3)} [${r.low.toFixed(3)}, ` +
      `${r.high.toFixed(3)}] | p ${r.p.toPrecision(2)} | ${verdictOf(r)}`,
  );

const timeOf = (passes: Pass[]): string => {
  const minutes = (ms: number) => (ms / 60_000).toFixed(1);
  const wait = passes.reduce((sum, p) => sum + p.waitMs, 0);
  const run = passes.reduce((sum, p) => sum + p.passMs, 0);
  const pass = median(passes.map((p) => p.passMs)) / 1000;
  return (
    `time: ${passes.length} passes, median pass ${pass.toFixed(1)} s, ` +
    `${minutes(run)} min in passes, ${minutes(wait)} min waiting for the host`
  );
};

const main = async (): Promise<void> => {
  const { values } = parseArgs({
    // pnpm passes the "--" that ends its own options through to the script.
    args: process.argv.slice(2).filter((a) => a !== "--"),
    options: {
      base: { type: "string" },
      aa: { type: "boolean", default: false },
      pairs: { type: "string", default: "20" },
      cases: { type: "string" },
      renderers: { type: "string", default: "gpu,software" },
      "max-load": { type: "string", default: "20" },
    },
  });
  if (!values.aa && values.base == null) throw new Error("pass --base <ref> or --aa");
  // Under nice, the worker CPU time of a case splits into two groups of passes (seen on
  // an M2 Max), which takes the A/A floor past 10%.
  const priority = os.getPriority();
  if (priority > 0)
    throw new Error(`run the bench at normal priority, not nice ${priority}`);
  const host = createHost(Number(values["max-load"]));
  const names = values.renderers.split(",");
  const renderers = (RENDERERS[process.platform] ?? []).filter((r) =>
    names.includes(r.name),
  );
  if (renderers.length === 0) throw new Error(`no renderer named ${values.renderers}`);
  const cases = parseCases(values.cases);
  const pairs = Number(values.pairs);

  const head = buildHead();
  const arms: Record<Arm, string> = { a: head, b: head };
  const server = await serve(arms);
  const { port } = server.address() as AddressInfo;
  // The floors of each renderer, from the A/A check of the browser that measures.
  const rendererFloors: Record<string, Floors> = {};
  const aaChecks: AARun[] = [];
  const aaRows: Row[] = [];
  const aaResults: CaseResult[] = [];
  const results: CaseResult[] = [];
  try {
    // A host needs a noise floor of each case for each browser version, GPU, and count
    // of pairs before it compares builds. Arm b serves the head in both modes.
    const probed: ProbedRenderer[] = [];
    for (const r of renderers) {
      const url = `http://127.0.0.1:${port}/b/${queryOf(cases[0])}`;
      const { browser, glRenderer } = await probe(r, url);
      const p = { ...r, glRenderer };
      probed.push(p);
      const key = {
        host: host.name,
        browser,
        renderer: r.name,
        glRenderer,
        pairs,
        version: BENCH_VERSION,
      };
      const known = readFloors(FLOORS, key);
      if (!values.aa && covers(known, cases)) {
        rendererFloors[r.name] = known;
        continue;
      }
      console.log(`A/A check: ${r.name} (${glRenderer}) on ${browser}`);
      const measured = await measureAll(host, port, [p], cases, pairs, aaResults);
      const rows = compareAll(measured, {});
      aaRows.push(...rows);
      const check = checkAA(rows, createRandom(START_VALUE));
      const date = new Date();
      // Each renderer's floors go to the file now, so a later failure keeps them.
      writeFloors(FLOORS, key, check.floors, date);
      rendererFloors[r.name] = readFloors(FLOORS, key);
      aaChecks.push({ ...key, date: date.toISOString(), check });
    }
    let compared: Row[] = [];
    if (!values.aa && values.base != null) {
      arms.a = buildBase(values.base);
      await measureAll(host, port, probed, cases, pairs, results);
      compared = compareAll(results, rendererFloors);
    }
    const passes = [...aaResults, ...results].flatMap((r) => r.passes);
    const lines = [
      `host: ${host.name}`,
      ...aaChecks.map(
        (f) =>
          `A/A ${f.renderer} (${f.glRenderer}) on ${f.browser}: ` +
          `${f.check.noisy ? "too noisy" : "quiet"}, ` +
          `false rate ${(f.check.falseRate * 100).toFixed(1)}%, floors ${floorsOf(f.check)}`,
      ),
      ...report(compared),
      `dropped passes: ${passes.filter((p) => p.dropped != null).length}`,
      timeOf(passes),
    ];
    const name = resultName();
    fs.mkdirSync(RESULTS, { recursive: true });
    fs.writeFileSync(
      `${name}.json`,
      JSON.stringify(
        {
          base: values.base,
          aa: aaChecks,
          aaRows,
          aaResults,
          results,
          rows: compared,
        },
        null,
        2,
      ),
    );
    fs.writeFileSync(`${name}.txt`, `${lines.join("\n")}\n`);
    console.log(lines.join("\n"));
    console.log(`wrote ${name}.json and ${name}.txt`);
  } catch (err) {
    const name = `${resultName()}.partial.json`;
    fs.mkdirSync(RESULTS, { recursive: true });
    fs.writeFileSync(
      name,
      JSON.stringify(
        { base: values.base, error: String(err), aaResults, results },
        null,
        2,
      ),
    );
    console.log(`wrote the finished cases to ${name}`);
    throw err instanceof Error ? err : new Error(String(err), { cause: err });
  } finally {
    server.close();
  }
};

await main();
