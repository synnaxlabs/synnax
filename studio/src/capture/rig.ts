// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mkdir, writeFile } from "node:fs/promises";
import path from "node:path";

import { TimeStamp } from "@synnaxlabs/client";
import { array, box, errors, sleep, TimeSpan } from "@synnaxlabs/x";
import {
  type Browser,
  type CDPSession,
  chromium,
  type Locator,
  type Page,
  type Worker,
} from "playwright";
import * as z from "zod";

import {
  CLICK_DWELL_S,
  CLICK_HOLD_S,
  CLICK_ZOOM_SETTLE_S,
  fitAmount,
  minimumJerk,
  RECT_ZOOM_MIN,
  TRAVEL_MAX_S,
  TRAVEL_MIN_S,
  TRAVEL_SCALE_S,
} from "@/director";
import type { CursorKind, Event, Meta, Point, Rect, Timeline } from "@/timeline";

export interface CaptureOptions {
  /** URL of the Console web build. */
  url: string;
  /** Directory receiving frames/ and timeline.json. */
  outDir: string;
  width?: number;
  height?: number;
  dsf?: number;
  fps?: number;
  theme?: "light" | "dark";
  headed?: boolean;
  /** Accepts self-signed certificates, for a capture Core served over TLS. */
  insecure?: boolean;
  /**
   * Hides the text caret. The native caret blinks on renderer wall time, which
   * capture cannot step, so it blinks fps/wall-rate times too fast in output.
   */
  hideCaret?: boolean;
  /**
   * Hides the notification feed (default true): environment noise like stale driver
   * warnings must not pollute shots. Disable for scripts that demonstrate
   * notifications.
   */
  hideNotifications?: boolean;
  /**
   * Port of the Core the capture runs against. Injected into the dev Console via its
   * dev-connection port override before the app boots.
   */
  corePort?: number;
  /**
   * Shows the Console as Synnax Desktop: the page stands in for the Desktop shell and
   * reports the capture core as the embedded one. Needs a Console dev server started
   * with VITE_DESKTOP=true.
   */
  desktop?: boolean;
  /**
   * The OS the Console draws for, such as its shortcut keys. The Console reads it from
   * the user agent, so a capture on a Mac can show Windows.
   */
  os?: OS;
  /**
   * Plays the script without recording a frame or a timeline, to check that it still
   * works. Stills are still saved.
   */
  rehearsal?: boolean;
  /**
   * Gives each recorded frame at least LIVE_FRAME_MS of real time, in a rehearsal too.
   * Set it for a script that waits on live events, so a faster capture does not make
   * its video longer.
   */
  live?: boolean;
}

/** An OS that a capture can show the Console on. */
export const osZ = z.enum(["macOS", "Windows"]);
export type OS = z.infer<typeof osZ>;

const PLATFORMS: Record<OS, string> = {
  macOS: "Macintosh; Intel Mac OS X 10_15_7",
  Windows: "Windows NT 10.0; Win64; x64",
};

/** Where Synnax Desktop keeps its files on each OS, as the Desktop shell reports. */
const DESKTOP_PATHS: Record<OS, { data: string; logs: string; save: string }> = {
  macOS: {
    data: "/Users/synnax/Library/Application Support/com.synnaxlabs.desktop/core",
    logs: "/Users/synnax/Library/Logs/com.synnaxlabs.desktop",
    save: "/Users/synnax/Desktop/synnax-diagnostics.zip",
  },
  Windows: {
    data: "C:\\Users\\synnax\\AppData\\Local\\com.synnaxlabs.desktop\\core",
    logs: "C:\\Users\\synnax\\AppData\\Local\\com.synnaxlabs.desktop\\logs",
    save: "C:\\Users\\synnax\\Desktop\\synnax-diagnostics.zip",
  },
};

const userAgent = (os: OS, chromeVersion: string): string =>
  `Mozilla/5.0 (${PLATFORMS[os]}) AppleWebKit/537.36 (KHTML, like Gecko) ` +
  `Chrome/${chromeVersion} Safari/537.36`;

/** Credentials of the user every capture connects as: the capture core's defaults. */
export const CREDENTIALS = { username: "synnax", password: "synnax-test-password" };

/** Mirrors DEV_PORT_KEY in console/src/platform/core/detectConnection.ts. */
const DEV_PORT_KEY = "synnax-dev-connection-port";

/**
 * Title of the page that a Core built without the Console serves. Mirrors
 * core/pkg/console/fallback.html.
 */
const NO_CONSOLE_TITLE = "Synnax Core";

/**
 * Stands in for the Synnax Desktop shell, which tells a Desktop build of the Console
 * how to reach its embedded Core. It answers that the Core at `connection` runs, the
 * API key and diagnostics commands with sample values, and records every other command
 * so that the capture fails on it.
 */
const desktopShell = (
  connection: Record<string, string | number>,
  os: OS,
): string => `(() => {
  const unanswered = [];
  window.__studioDesktop = { asked: false, unanswered };
  window.__TAURI_EVENT_PLUGIN_INTERNALS__ = { unregisterListener: () => {} };
  let callbacks = 0;
  let apiKey = null;
  const line = (age, level, logger, msg) =>
    JSON.stringify({ level, ts: Date.now() / 1000 - age, logger, msg });
  const answers = {
    supervisor_api_key: () => apiKey,
    supervisor_legacy_api_key: () => null,
    supervisor_save_api_key: (args) => {
      apiKey = args.apiKey;
      return true;
    },
    supervisor_diagnostics: () => ({
      version: "0.62.0",
      history: {
        starts: 1,
        exits: 0,
        failures: 0,
        readies: 1,
        readyAt: Date.now() - 540000,
        timeToReadyMs: 1840,
        lastExit: null,
        waits: 0,
        lastWaitMs: null,
      },
      dataDir: ${JSON.stringify(DESKTOP_PATHS[os].data)},
      logDir: ${JSON.stringify(DESKTOP_PATHS[os].logs)},
      dataSize: 184549376,
    }),
    supervisor_log_tail: () =>
      [
        line(540, "info", "cesium", "opened database"),
        line(539, "info", "aspen", "joined cluster"),
        line(539, "info", "api", "serving on 127.0.0.1:9090"),
        line(538, "info", "core", "ready"),
        line(120, "info", "auth", "created API key"),
      ].join("\\n"),
    supervisor_export_diagnostics: () => null,
    "plugin:dialog|save": () => ${JSON.stringify(DESKTOP_PATHS[os].save)},
  };
  window.__TAURI_INTERNALS__ = {
    metadata: { currentWindow: { label: "main" }, currentWebview: { label: "main" } },
    transformCallback: () => ++callbacks,
    unregisterCallback: () => {},
    invoke: async (cmd, args) => {
      if (cmd === "supervisor_status") {
        window.__studioDesktop.asked = true;
        return { state: "running", connection: ${JSON.stringify(connection)} };
      }
      if (cmd === "plugin:event|listen") return args.handler;
      if (cmd === "plugin:event|unlisten") return null;
      if (cmd in answers) return answers[cmd](args);
      unanswered.push(cmd);
      throw new Error("Studio's Desktop shell cannot answer " + cmd);
    },
  };
})()`;

/** WebP quality of a still, from 0 to 100. */
const STILL_QUALITY = 92;

/** Virtual time each step of jumpToWall runs. Longer steps can time out connections. */
const JUMP_STEP_MS = 100;

/** Real time between jumpToWall steps, so requests answer before they time out. */
const JUMP_PAUSE_MS = 20;

/** Steps in a row without a new low in the lag after which jumpToWall gives up. */
const JUMP_STALL_STEPS = 20;

/** The step limit of jumpToWall, as a multiple of the steps the lag needs at best. */
const JUMP_STEP_BUDGET = 10;

/** How long a failed worker call waits for its worker to close before it throws. */
const WORKER_CLOSE_GRACE_MS = 1000;

/**
 * Least real time that each recorded frame of a live capture takes. The live scripts
 * were written at this pace, so a change to it changes how long their videos are.
 */
const LIVE_FRAME_MS = 170;

/** A page worker with the Studio clock installed. */
interface StudioWorker {
  worker: Worker;
  /** Resolves once the clock and frame hooks are in the worker. */
  installed: Promise<void>;
  /** Resolves when the worker closes. */
  closed: Promise<void>;
}

/**
 * Pauses any newly discovered Web Animations (CSS transitions/animations, WAAPI) and
 * advances them manually per tick, so compositor-clocked motion steps in lockstep with
 * the captured virtual clock instead of wall time.
 */
const ANIMATION_STEPPER = `(() => {
  const elapsed = new WeakMap();
  window.__studioStepAnimations = (dt) => {
    for (const anim of document.getAnimations()) {
      try {
        if (anim.playState === "finished" || anim.playState === "idle") continue;
        if (!elapsed.has(anim)) {
          anim.pause();
          elapsed.set(anim, Number(anim.currentTime ?? 0));
        }
        const t = elapsed.get(anim) + dt;
        elapsed.set(anim, t);
        const timing = anim.effect?.getComputedTiming();
        const end = timing == null ? null : Number(timing.endTime);
        if (end != null && Number.isFinite(end) && t >= end) anim.finish();
        else anim.currentTime = t;
      } catch {}
    }
  };
})();`;

/**
 * The virtual clock's performance shim records no entries, so Monaco reads `undefined`
 * back from its own measures and throws inside a timer, killing the tick. An empty
 * result becomes one zero-length entry.
 */
const PERFORMANCE_ENTRIES = `(() => {
  const base = performance.getEntriesByName.bind(performance);
  performance.getEntriesByName = (...args) => {
    const entries = base(...args);
    return entries.length > 0 ? entries : [{ duration: 0, startTime: 0 }];
  };
})();`;

/**
 * The browser draws a drag's picture outside the page, so screenshots miss it. A copy
 * of the element passed to `setDragImage` follows the pointer in its place until the
 * drag ends. No mouse events fire during a drag, so the next one means it has ended.
 */
const DRAG_PREVIEW = `(() => {
  const setDragImage = DataTransfer.prototype.setDragImage;
  let ghost = null;
  let offset = { x: 0, y: 0 };
  const clear = () => {
    ghost?.remove();
    ghost = null;
  };
  DataTransfer.prototype.setDragImage = function (image, x, y) {
    clear();
    ghost = image.cloneNode(true);
    ghost.style.visibility = "hidden";
    ghost.style.opacity = "0.8";
    offset = { x, y };
    document.body.appendChild(ghost);
    return setDragImage.call(this, image, x, y);
  };
  addEventListener("dragover", (e) => {
    if (ghost == null) return;
    const left = e.clientX - offset.x;
    const top = e.clientY - offset.y;
    ghost.style.transform = "translate(" + left + "px, " + top + "px)";
    ghost.style.visibility = "visible";
  }, true);
  for (const type of ["drop", "dragend", "mousemove", "mousedown"])
    addEventListener(type, clear, true);
})();`;

/**
 * Replaces a worker's `Date` and `performance.now` with a clock the rig sets each tick.
 * Playwright's page clock never reaches workers, and the Aether worker stamps and
 * windows live telemetry with them.
 */
const workerClock = (origin: number): string => `(() => {
  const RealDate = Date;
  const perfBase = performance.now();
  const clock = { now: ${origin}, app: 0 };
  globalThis.Date = class extends RealDate {
    constructor(...args) {
      super(...(args.length === 0 ? [clock.now] : args));
    }
    static now() {
      return clock.now;
    }
  };
  performance.now = () => perfBase + clock.app;
  globalThis.__studioSetClock = (now, app) => {
    clock.now = now;
    clock.app = app;
  };
})()`;

/**
 * Lets a screenshot wait for animation frames in a worker that draws. The wait asks for
 * the frames itself, because the Aether worker asks for none while it has nothing to
 * draw.
 */
const WORKER_FRAMES = `(() => {
  const raf = globalThis.requestAnimationFrame?.bind(globalThis);
  if (raf == null) return;
  let draws = false;
  globalThis.requestAnimationFrame = (cb) => {
    draws = true;
    return raf(cb);
  };
  globalThis.__studioFrames = async (n) => {
    for (let i = 0; draws && i < n; i++) await new Promise((resolve) => raf(resolve));
  };
})()`;

/** Edges of the box around a set of rects. */
interface Bounds {
  left: number;
  top: number;
  right: number;
  bottom: number;
}

const bounds = (rects: Rect[]): Bounds => {
  const { one, two } = box.bound(
    rects.map(({ x, y, width, height }) => box.construct(x, y, width, height)),
  );
  return { left: one.x, top: one.y, right: two.x, bottom: two.y };
};

/**
 * CaptureSession drives the Console under a stepped virtual clock, saving one lossless
 * PNG per tick while recording and logging every synthetic input event to the timeline.
 * Actions dispatch real Playwright input; the on-screen cursor is synthesized later by
 * the director, so nothing cursor-shaped renders here.
 */
export class CaptureSession {
  private readonly browser: Browser;
  readonly page: Page;
  private readonly cdp: CDPSession;
  private readonly opts: Required<CaptureOptions>;
  private readonly events: Event[] = [];
  private readonly samplers = new Map<string, () => number>();
  private readonly tracks: Record<string, number[]> = {};
  private readonly stills: Record<string, Record<string, Rect>> = {};
  private frame = 0;
  /** Settles when the last frame is on disk. */
  private written: Promise<void> = Promise.resolve();
  /** When the last tick ended, in real time. */
  private tickedAt = 0;
  private appMs = 0;
  /** Wall time in epoch milliseconds at which the virtual clock started. */
  private readonly origin0: number;
  private readonly workers: Set<StudioWorker>;
  private recording = false;
  private speed = 1;
  private cursor: Point;
  private cursorRect: Rect | undefined;
  private travelStart = 0;
  private lastPress = -Infinity;
  private origin: Point | null = null;
  private openZoom: {
    tick: number;
    point: Point;
    rect?: Rect;
    amount?: number;
  } | null = null;

  private constructor(
    browser: Browser,
    page: Page,
    cdp: CDPSession,
    opts: Required<CaptureOptions>,
    origin: number,
    workers: Set<StudioWorker>,
  ) {
    this.origin0 = origin;
    this.workers = workers;
    this.browser = browser;
    this.page = page;
    this.cdp = cdp;
    this.opts = opts;
    this.cursor = { x: opts.width / 2, y: opts.height / 2 };
  }

  static async launch(options: CaptureOptions): Promise<CaptureSession> {
    const opts: Required<CaptureOptions> = {
      width: 1600,
      height: 900,
      dsf: 2,
      fps: 60,
      theme: "light",
      headed: false,
      insecure: false,
      hideCaret: false,
      hideNotifications: true,
      corePort: 9090,
      desktop: false,
      os: "macOS",
      rehearsal: false,
      live: false,
      ...options,
    };
    const browser = await chromium.launch({
      // Playwright's default headless browser draws in software, which takes three
      // times as long to read a frame back. This one draws on the GPU.
      channel: "chromium",
      headless: !opts.headed,
      args: [
        "--force-color-profile=srgb",
        "--hide-scrollbars",
        // Without this, each screenshot waits for the next refresh of the screen.
        "--disable-frame-rate-limit",
        // ignoreHTTPSErrors does not reach WebSocket TLS.
        ...(opts.insecure ? ["--ignore-certificate-errors"] : []),
      ],
    });
    const context = await browser.newContext({
      viewport: { width: opts.width, height: opts.height },
      deviceScaleFactor: opts.dsf,
      colorScheme: opts.theme,
      ignoreHTTPSErrors: opts.insecure,
      userAgent: userAgent(opts.os, browser.version()),
    });
    const page = await context.newPage();
    const origin = Date.now();
    await page.clock.install({ time: origin });
    const workers = new Set<StudioWorker>();
    page.on("worker", (worker) => {
      const handle: StudioWorker = {
        worker,
        installed: worker
          .evaluate(workerClock(origin))
          .then(async () => await worker.evaluate(WORKER_FRAMES)),
        closed: new Promise((resolve) => worker.once("close", () => resolve())),
      };
      // inWorkers awaits the install, so a real install failure still throws there.
      handle.installed.catch(() => undefined);
      workers.add(handle);
      void handle.closed.then(() => workers.delete(handle));
    });
    await page.addInitScript(ANIMATION_STEPPER);
    await page.addInitScript(PERFORMANCE_ENTRIES);
    await page.addInitScript(DRAG_PREVIEW);
    await page.addInitScript(
      `localStorage.setItem(${JSON.stringify(DEV_PORT_KEY)}, ${JSON.stringify(String(opts.corePort))});`,
    );
    if (opts.desktop)
      await page.addInitScript(
        desktopShell(
          { host: "localhost", port: opts.corePort, ...CREDENTIALS },
          opts.os,
        ),
      );
    const rules = [
      // The theme halves this width at a pixel ratio of 2. The scale of a capture draws
      // a 0.5 px shadow as it is but a 0.5 px border at 1 px, so edges would not match.
      ":root { --pluto-border-width: 1px !important; }",
      // The renderer blinks the caret on wall time, ~6x fast against the stepped
      // virtual clock; a solid caret reads normally at any rate.
      "* { caret-animation: manual !important; }",
      ...(opts.hideCaret ? ["* { caret-color: transparent !important; }"] : []),
      ...(opts.hideNotifications
        ? [".lyra-notification, .console-notifications { display: none !important; }"]
        : []),
    ];
    await page.addInitScript(`document.addEventListener("DOMContentLoaded", () => {
        const style = document.createElement("style");
        style.textContent = ${JSON.stringify(rules.join("\n"))};
        document.head.appendChild(style);
      });`);
    await page.goto(opts.url, { timeout: 30_000 });
    if ((await page.title()) === NO_CONSOLE_TITLE) {
      await browser.close();
      throw new Error(
        `the Core at ${opts.url} was built without the Console: build both as ` +
          "studio/README.md says, or pass --url with the address of a dev server",
      );
    }
    const cdp = await context.newCDPSession(page);
    // A screenshot uses the scale of its own session, and this one does not know the
    // scale that the context set. Without this, frames come at the screen's scale.
    await cdp.send("Emulation.setDeviceMetricsOverride", {
      width: opts.width,
      height: opts.height,
      deviceScaleFactor: opts.dsf,
      mobile: false,
    });
    await mkdir(path.join(opts.outDir, "frames"), { recursive: true });
    const session = new CaptureSession(browser, page, cdp, opts, origin, workers);
    if (opts.desktop) await session.awaitDesktop();
    return session;
  }

  /**
   * awaitDesktop waits for the Console to ask the Desktop shell for its Core, which
   * only a Desktop build does. Closes the browser and throws when it never asks.
   */
  private async awaitDesktop(): Promise<void> {
    for (let i = 0; i < 600; i++) {
      if (await this.page.evaluate(() => (window as any).__studioDesktop.asked)) return;
      await this.settle(this.tickMs);
    }
    await this.browser.close();
    throw new Error(
      `the Console at ${this.opts.url} is not a Desktop build: serve it with ` +
        "VITE_DESKTOP=true",
    );
  }

  /** now returns the virtual clock's time, which the page and its workers read. */
  now(): TimeStamp {
    return TimeStamp.milliseconds(this.origin0 + this.appMs);
  }

  /** advance runs the virtual clock forward ms in the page and every worker. */
  private async advance(ms: number): Promise<void> {
    await this.page.clock.runFor(ms);
    this.appMs += ms;
    const now = this.origin0 + this.appMs;
    const app = this.appMs;
    await this.inWorkers(`globalThis.__studioSetClock(${now}, ${app})`);
  }

  /** inWorkers runs script in every live worker, skipping one that closes during it. */
  private async inWorkers(script: string): Promise<void> {
    await Promise.all(
      [...this.workers].map(async ({ worker, installed, closed }) => {
        try {
          await installed;
          await worker.evaluate(script);
        } catch (e) {
          const gone = await Promise.race([
            closed.then(() => true),
            sleep.sleep(TimeSpan.milliseconds(WORKER_CLOSE_GRACE_MS)).then(() => false),
          ]);
          if (!gone) throw errors.fromUnknown(e);
        }
      }),
    );
  }

  /**
   * jumpToWall runs the virtual clock forward to wall time without capturing. Use it
   * before UI that compares the time now with samples stamped on wall time, which the
   * virtual clock falls behind. Throws if the clock stops catching up or runs out of
   * steps.
   */
  async jumpToWall(): Promise<void> {
    const lag = (): number => Date.now() - (this.origin0 + this.appMs);
    let current = lag();
    let lowest = current;
    let stalled = 0;
    const budget = JUMP_STEP_BUDGET * Math.ceil(current / JUMP_STEP_MS);
    for (let step = 0; current > JUMP_STEP_MS; step++) {
      if (step >= budget || stalled >= JUMP_STALL_STEPS)
        throw new Error("the virtual clock cannot catch up to wall time");
      await this.advance(JUMP_STEP_MS);
      await sleep.sleep(TimeSpan.milliseconds(JUMP_PAUSE_MS));
      current = lag();
      if (current < lowest) {
        lowest = current;
        stalled = 0;
      } else stalled++;
    }
  }

  private get tickMs(): number {
    return 1000 / this.opts.fps;
  }

  /** App-time milliseconds represented by one captured output frame. */
  private get stepMs(): number {
    return this.tickMs * this.speed;
  }

  /**
   * setSpeed changes the presentation speed of subsequent capture: each output frame
   * represents `factor` frames of app time, so factor > 1 fast-forwards (e.g. speed
   * through typing) and factor < 1 is smooth slow motion (each captured frame samples a
   * smaller clock step; no interpolation involved). Durations passed to hold/type
   * remain in app time, so a hold(1000) at speed 2 occupies half a second of video.
   */
  setSpeed(factor: number): void {
    if (!(factor > 0)) throw new Error(`speed must be positive, got ${factor}`);
    this.speed = factor;
  }

  /**
   * tick advances the virtual clock one frame and captures it if recording. At normal
   * speed it never outruns real time: the Console times its connections on the virtual
   * clock, and would drop the Core before the next keep-alive arrives.
   */
  async tick(): Promise<void> {
    await this.step();
    const atLeast = this.opts.live && this.recording ? LIVE_FRAME_MS : this.tickMs;
    const left = this.tickedAt + atLeast - performance.now();
    if (left > 0) await sleep.sleep(TimeSpan.milliseconds(left));
    this.tickedAt = performance.now();
  }

  private async step(): Promise<void> {
    await this.advance(this.stepMs);
    await this.page.evaluate(
      (dt) => (window as any).__studioStepAnimations?.(dt),
      this.stepMs,
    );
    if (!this.recording) return;
    const data = this.opts.rehearsal ? null : await this.grab("png", true);
    for (const [track, sample] of this.samplers) this.tracks[track].push(sample());
    if (data != null) {
      const name = String(this.frame).padStart(6, "0");
      // The next frame draws during this write, because a slow disk takes nearly as
      // long to save a frame as the browser takes to draw one.
      await this.written;
      this.written = writeFile(
        path.join(this.opts.outDir, "frames", `${name}.png`),
        data,
      );
      // The next frame and finish await the write, so a failure still throws there.
      this.written.catch(() => undefined);
    }
    this.frame++;
  }

  /** grab captures the viewport at full device resolution. */
  private async grab(
    format: "png" | "webp",
    optimizeForSpeed: boolean,
    quality?: number,
  ): Promise<Buffer> {
    await this.drawn();
    const { data } = await this.cdp.send("Page.captureScreenshot", {
      format,
      quality,
      fromSurface: true,
      optimizeForSpeed,
      captureBeyondViewport: false,
    });
    return Buffer.from(data, "base64");
  }

  /**
   * still saves the current frame as `<outDir>/stills/<name>.webp`, and the box around
   * each region's elements, in CSS pixels, to `<outDir>/stills/regions.json`. Recording
   * does not need to be on. Throws when a region matches no visible element or runs off
   * the screen, or when the name is already taken.
   */
  async still(
    name: string,
    regions: Record<string, Locator | Locator[]> = {},
  ): Promise<void> {
    if (name in this.stills) throw new Error(`still "${name}" is already taken`);
    const boxes: Record<string, Rect> = {};
    for (const [region, targets] of Object.entries(regions)) {
      const rects = [];
      for (const target of array.toArray(targets))
        for (const el of await target.all()) {
          const box = await el.boundingBox();
          if (box != null && box.width > 0 && box.height > 0) rects.push(box);
        }
      if (rects.length === 0)
        throw new Error(`region "${region}" of still "${name}" shows nothing`);
      const { left, top, right, bottom } = bounds(rects);
      if (left < 0 || top < 0 || right > this.opts.width || bottom > this.opts.height)
        throw new Error(`region "${region}" of still "${name}" runs off the screen`);
      const round = (v: number): number => Math.round(v * 100) / 100;
      boxes[region] = {
        x: round(left),
        y: round(top),
        width: round(right - left),
        height: round(bottom - top),
      };
    }
    this.stills[name] = boxes;
    const dir = path.join(this.opts.outDir, "stills");
    await mkdir(dir, { recursive: true });
    await writeFile(
      path.join(dir, `${name}.webp`),
      await this.grab("webp", false, STILL_QUALITY),
    );
    const { width, height } = this.opts;
    await writeFile(
      path.join(dir, "regions.json"),
      JSON.stringify({ width, height, stills: this.stills }, null, 2),
    );
  }

  /**
   * drawn waits two animation frames in every worker that draws. One is not enough when
   * the browser draws in software: the screenshot can still show the frame before.
   */
  private async drawn(): Promise<void> {
    await this.inWorkers("globalThis.__studioFrames?.(2)");
  }

  /** settle advances virtual time without capturing; use during setup. */
  async settle(ms: number): Promise<void> {
    const ticks = Math.ceil(ms / this.tickMs);
    for (let i = 0; i < ticks; i++) {
      await this.advance(this.tickMs);
      await this.page.evaluate(
        (dt) => (window as any).__studioStepAnimations?.(dt),
        this.tickMs,
      );
    }
  }

  /**
   * settleWall waits real time without advancing the virtual clock. Live telemetry
   * streams and the Aether render loop run on wall time, so setup uses this to let a
   * plot's stream buffer fill before recording starts.
   */
  async settleWall(ms: number): Promise<void> {
    await sleep.sleep(TimeSpan.milliseconds(ms));
  }

  /**
   * startRecording begins frame capture: the cursor origin is its position now
   * and input events from setup are dropped, so scripts can stage the shot with
   * the same helpers they record with.
   */
  startRecording(): void {
    this.recording = true;
    this.origin = { ...this.cursor };
    this.events.length = 0;
  }

  /**
   * track samples a value once per recorded frame under the given name, so a film can
   * draw it. Tracks are set before recording, so every track spans every frame.
   */
  track(name: string, sample: () => number): void {
    if (this.recording) throw new Error(`track "${name}" set after startRecording`);
    if (this.samplers.has(name)) throw new Error(`track "${name}" is already set`);
    this.samplers.set(name, sample);
    this.tracks[name] = [];
  }

  /** hold captures ms of app time (scaled to video time by the current speed). */
  async hold(ms: number): Promise<void> {
    const ticks = Math.round(ms / this.stepMs);
    for (let i = 0; i < ticks; i++) await this.tick();
  }

  private async resolve(
    target: Locator | Point,
    text = false,
  ): Promise<{ point: Point; rect?: Rect; cursor?: CursorKind }> {
    if ("x" in target && typeof target.x === "number") return { point: target };
    const locator = target as Locator;
    let box = await locator.boundingBox();
    if (box == null) throw new Error("capture target has no bounding box");
    if (text) {
      // A text element can stretch far past its glyphs (flex-grown rows), so measure
      // the rendered text itself and aim there.
      const glyphs = await locator
        .evaluate((el) => {
          const range = document.createRange();
          range.selectNodeContents(el);
          const r = range.getBoundingClientRect();
          return { x: r.x, y: r.y, width: r.width, height: r.height };
        })
        .catch(() => null);
      if (glyphs != null && glyphs.width > 0) box = glyphs;
    }
    const style = await locator
      .evaluate((el) => getComputedStyle(el).cursor)
      .catch(() => "default");
    const cursor: CursorKind =
      style === "pointer" ? "pointer" : style === "text" ? "text" : "default";
    return {
      point: { x: box.x + box.width / 2, y: box.y + box.height / 2 },
      rect: box,
      cursor,
    };
  }

  private travelTicks(to: Point): number {
    const { width, height, fps } = this.opts;
    const d = Math.hypot(to.x - this.cursor.x, to.y - this.cursor.y);
    const diag = Math.hypot(width, height);
    const s = Math.min(
      TRAVEL_MAX_S,
      TRAVEL_MIN_S + TRAVEL_SCALE_S * Math.sqrt(d / diag),
    );
    return Math.round((s * fps) / this.speed);
  }

  /**
   * moveTo travels the virtual cursor to the target: the travel time elapses on
   * screen first, then the real mouse move dispatches so hover state appears at
   * arrival, matching the synthesized cursor's arrival in post.
   */
  async moveTo(target: Locator | Point, opts?: { text?: boolean }): Promise<Point> {
    let { point: to, rect, cursor } = await this.resolve(target, opts?.text);
    const duration = this.travelTicks(to);
    this.travelStart = this.frame;
    for (let i = 0; i < duration; i++) await this.tick();
    // Layout can shift while travel ticks elapse (drawer/dialog animations), so
    // re-resolve locators right before input dispatch; raw mouse events land on
    // coordinates, not elements, and stale ones hit the wrong target.
    if (!("x" in target && typeof target.x === "number"))
      ({ point: to, rect, cursor } = await this.resolve(target, opts?.text));
    this.events.push({ type: "move", tick: this.frame, ...to, duration, rect, cursor });
    await this.page.mouse.move(to.x, to.y);
    this.cursor = to;
    this.cursorRect = rect;
    await this.tick();
    return to;
  }

  private async pressRelease(
    at: Point,
    button: "left" | "right",
    zoom?: boolean,
    clickCount = 1,
  ): Promise<void> {
    if (clickCount === 1) await this.dwell(zoom);
    this.lastPress = this.frame;
    this.events.push({
      type: "pointerdown",
      tick: this.frame,
      ...at,
      button,
      rect: this.cursorRect,
      ...(zoom === false && { zoom }),
    });
    await this.page.mouse.down({ button, clickCount });
    await this.hold(80);
    this.events.push({ type: "pointerup", tick: this.frame, ...at, button });
    await this.page.mouse.up({ button, clickCount });
    await this.tick();
  }

  /**
   * dwell holds a click that lands in a zoomed shot until the camera settles and
   * the cursor rests on the target, so the viewer sees the target before the press.
   * The zoom starts at the open authored zoom, or else at the cursor's departure,
   * where the director anchors an auto zoom.
   */
  private async dwell(zoom?: boolean): Promise<void> {
    if (!this.recording) return;
    const { width, height, fps } = this.opts;
    let start = this.openZoom?.tick;
    if (start == null) {
      if (zoom === false) return;
      const rect = this.cursorRect;
      if (rect != null && fitAmount(rect, width, height) < RECT_ZOOM_MIN) return;
      start = this.travelStart;
    }
    const settle = Math.round(CLICK_ZOOM_SETTLE_S * fps) - (this.frame - start);
    const ticks = Math.max(Math.round(CLICK_DWELL_S * fps), settle);
    for (let i = 0; i < ticks; i++) await this.tick();
  }

  /**
   * click travels to the target, presses, and releases. Pass `zoom: false` when the
   * click swaps out the whole view, so the camera does not punch into content that is
   * about to disappear. Pass `text: true` to aim at the target's rendered text instead
   * of its element box.
   */
  async click(
    target: Locator | Point,
    opts?: { zoom?: boolean; text?: boolean },
  ): Promise<void> {
    await this.pressRelease(await this.moveTo(target, opts), "left", opts?.zoom);
  }

  /**
   * doubleClick travels to the target and clicks twice. The browser pairs the clicks by
   * click count, not timing, so the virtual clock cannot break them up.
   */
  async doubleClick(
    target: Locator | Point,
    opts?: { zoom?: boolean; text?: boolean },
  ): Promise<void> {
    const at = await this.moveTo(target, opts);
    await this.pressRelease(at, "left", opts?.zoom);
    await this.hold(60);
    await this.pressRelease(at, "left", opts?.zoom, 2);
  }

  /** rightClick travels to the target and opens its context menu. */
  async rightClick(
    target: Locator | Point,
    opts?: { zoom?: boolean; text?: boolean },
  ): Promise<void> {
    await this.pressRelease(await this.moveTo(target, opts), "right", opts?.zoom);
  }

  /**
   * drag presses at `from`, travels to `to` with the button held, and releases. Unlike
   * moveTo, the real mouse tracks the travel tick by tick (along the same minimum-jerk
   * profile the director renders), so drag interactions follow the cursor on screen.
   * With a list of stops, the drag rests `pauseMs` on each stop before the last, and
   * resolves each stop only when it travels there.
   */
  async drag(
    from: Locator | Point,
    to: Locator | Point | Array<Locator | Point>,
    opts?: { zoom?: boolean; pauseMs?: number },
  ): Promise<void> {
    const start = await this.moveTo(from);
    await this.dwell(opts?.zoom);
    this.lastPress = this.frame;
    this.events.push({
      type: "pointerdown",
      tick: this.frame,
      ...start,
      button: "left",
      rect: this.cursorRect,
      ...(opts?.zoom === false && { zoom: opts.zoom }),
    });
    await this.page.mouse.down();
    await this.hold(120);

    const stops = array.toArray(to);
    for (const [i, stop] of stops.entries()) {
      if (i > 0) await this.hold(opts?.pauseMs ?? 120);
      const origin = this.cursor;
      const { point: dest, rect, cursor } = await this.resolve(stop);
      const duration = this.travelTicks(dest);
      for (let t = 1; t <= duration; t++) {
        const s = minimumJerk(t / duration);
        await this.page.mouse.move(
          origin.x + (dest.x - origin.x) * s,
          origin.y + (dest.y - origin.y) * s,
        );
        await this.tick();
      }
      this.events.push({
        type: "move",
        tick: this.frame,
        ...dest,
        duration,
        rect,
        cursor,
      });
      this.cursor = dest;
      this.cursorRect = rect;
    }
    await this.hold(120);

    this.events.push({
      type: "pointerup",
      tick: this.frame,
      ...this.cursor,
      button: "left",
    });
    await this.page.mouse.up();
    await this.tick();
  }

  /**
   * zoom opens a camera zoom framing the target until endZoom (or finish) closes it.
   * When amount is omitted the director derives it from the target's rect: as tight as
   * the framing margin allows. A list of locators frames the box around them, no deeper
   * than amount. The director caps every amount at the deepest zoom the render keeps
   * crisp. Throws when a target is hidden.
   */
  async zoom(target: Locator | Locator[] | Point, amount?: number): Promise<void> {
    if (this.openZoom != null) this.endZoom();
    this.clampZoomEnds();
    if (Array.isArray(target)) {
      const rects = [];
      for (const locator of target) {
        const box = await locator.boundingBox();
        if (box == null) throw new Error("a zoom target is hidden");
        rects.push(box);
      }
      const { left, top, right, bottom } = bounds(rects);
      const { width, height } = this.opts;
      const fit = fitAmount(
        { x: left, y: top, width: right - left, height: bottom - top },
        width,
        height,
      );
      this.openZoom = {
        tick: this.frame,
        point: { x: (left + right) / 2, y: (top + bottom) / 2 },
        amount: amount == null ? fit : Math.min(amount, fit),
      };
      return;
    }
    const { point, rect } = await this.resolve(target);
    if (amount == null && rect == null)
      throw new Error("zoom on a bare point requires an explicit amount");
    this.openZoom = { tick: this.frame, point, rect, amount };
  }

  /**
   * endZoom closes the open zoom, returning the camera to the full frame. A zoom that
   * saw a click holds until CLICK_HOLD_S past it, unless a later zoom opens or the
   * recording ends first.
   */
  endZoom(): void {
    if (this.openZoom == null) return;
    const { tick, point, rect, amount } = this.openZoom;
    this.openZoom = null;
    if (this.frame <= tick) return;
    const hold =
      this.lastPress >= tick
        ? this.lastPress + Math.round(CLICK_HOLD_S * this.opts.fps)
        : 0;
    this.events.push({
      type: "zoom",
      tick,
      endTick: Math.max(this.frame, hold),
      amount,
      ...point,
      rect,
    });
  }

  /**
   * mark names the current frame so a film's shots can cut to it. A locator or
   * rect target records the region a shot framing the mark fits. Marks exist only
   * while recording, and each name is used once per capture.
   */
  async mark(name: string, target?: Locator | Rect): Promise<void> {
    if (!this.recording) throw new Error(`mark "${name}" set before startRecording`);
    if (this.events.some((e) => e.type === "mark" && e.name === name))
      throw new Error(`mark "${name}" is already set`);
    let rect: Rect | undefined;
    if (target != null)
      rect = "width" in target ? target : (await this.resolve(target)).rect;
    this.events.push({ type: "mark", tick: this.frame, name, rect });
  }

  /** clampZoomEnds cuts any authored zoom hold that runs past the current frame. */
  private clampZoomEnds(): void {
    for (const e of this.events)
      if (e.type === "zoom" && e.endTick > this.frame) e.endTick = this.frame;
  }

  /**
   * type enters text at a human cadence: each key waits about msPerChar, jittered
   * by a seeded sequence so a re-render of the same script lands identically.
   */
  async type(text: string, msPerChar = 120): Promise<void> {
    let seed = text.length;
    for (const char of text) {
      this.events.push({ type: "key", tick: this.frame, key: char });
      await this.page.keyboard.type(char);
      seed = (seed * 1103515245 + 12345) & 0x7fffffff;
      await this.hold(msPerChar * (0.6 + (seed % 1000) / 1250));
    }
  }

  /** press dispatches a single named key (e.g. "Enter", "Escape"). */
  async press(key: string): Promise<void> {
    this.events.push({ type: "key", tick: this.frame, key });
    await this.page.keyboard.press(key);
    await this.tick();
  }

  /**
   * paste gives text to the focused element as a paste from the clipboard, so an editor
   * takes it whole instead of indenting or closing brackets as it would for typed keys.
   */
  async paste(text: string): Promise<void> {
    this.events.push({ type: "key", tick: this.frame, key: "ControlOrMeta+v" });
    await this.page.evaluate((t) => {
      const clipboardData = new DataTransfer();
      clipboardData.setData("text/plain", t);
      const event = new ClipboardEvent("paste", {
        clipboardData,
        bubbles: true,
        cancelable: true,
      });
      document.activeElement?.dispatchEvent(event);
    }, text);
    await this.tick();
  }

  /**
   * waitFor advances virtual time until the locator is visible or the condition holds,
   * so app timers keep firing while the rig waits.
   */
  async waitFor(target: Locator | (() => boolean), timeoutTicks = 600): Promise<void> {
    const met = async (): Promise<boolean> =>
      typeof target === "function"
        ? target()
        : await target.isVisible().catch(() => false);
    for (let i = 0; i < timeoutTicks; i++) {
      if (await met()) return;
      await this.tick();
    }
    throw new Error(`timed out waiting for ${String(target)}`);
  }

  /** waitForHidden polls until the locator disappears, advancing virtual time. */
  async waitForHidden(locator: Locator, timeoutTicks = 600): Promise<void> {
    for (let i = 0; i < timeoutTicks; i++) {
      if (!(await locator.isVisible().catch(() => false))) return;
      await this.tick();
    }
    throw new Error(`timed out waiting for ${String(locator)} to hide`);
  }

  /**
   * saveScreen writes what the page shows now to <outDir>/<name>.png, and its elements
   * to <name>.html.
   */
  async saveScreen(name: string): Promise<void> {
    const file = path.join(this.opts.outDir, name);
    await this.page.screenshot({ path: `${file}.png` });
    await writeFile(`${file}.html`, await this.page.content());
  }

  /** finish writes the timeline and closes the browser, returning the timeline. */
  async finish(): Promise<Timeline> {
    this.endZoom();
    this.clampZoomEnds();
    const meta: Meta = {
      version: 1,
      fps: this.opts.fps,
      width: this.opts.width,
      height: this.opts.height,
      dsf: this.opts.dsf,
      theme: this.opts.theme,
      frames: Math.max(1, this.frame),
    };
    const timeline: Timeline = {
      meta,
      events: this.events,
      origin: this.origin ?? this.cursor,
      tracks: this.tracks,
    };
    if (!this.opts.rehearsal)
      await writeFile(
        path.join(this.opts.outDir, "timeline.json"),
        JSON.stringify(timeline, null, 2),
      );
    const unanswered: string[] = this.opts.desktop
      ? await this.page.evaluate(() => (window as any).__studioDesktop.unanswered)
      : [];
    await this.browser.close();
    await this.written;
    if (unanswered.length > 0)
      throw new Error(
        `the Console asked the Desktop shell for ${unanswered.join(", ")}, which ` +
          "Studio does not answer",
      );
    return timeline;
  }
}
