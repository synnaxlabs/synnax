// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type destructor, xy } from "@synnaxlabs/x";
import * as z from "zod";

import type { status } from "@/status/aether";
import { draw2d } from "@/vis/draw2d";
import type { CanvasVariant } from "@/vis/render/context";
import type { RenderReason } from "@/vis/render/controller";
import { Stats } from "@/vis/render/stats";

/**
 * Draws a component inside damage, the boxes in canvas pixels that the loop cleared in
 * the region of the request. The loop clips the draw to them.
 */
export interface Renderer {
  (damage: readonly box.Box[]): void;
}

/**
 * A request to render a component in the Aether visualization tree. Submit a complete
 * version of this request to the {@link Loop} to render a component.
 */
export interface Request {
  /**
   * A key identifying the component requesting the render. This helps to prevent
   * duplicate renders for the same component from being executed.
   */
  key: string;
  /**
   * How soon the request must draw. A high request draws in the next frame. A low
   * request draws once the frame has time for it, oldest first. {@link priorityOf}
   * gives the priority of a reason.
   */
  priority: Priority;
  /**
   * The canvases that the component draws on. The loop clears only these, so the
   * component must draw on no other canvas.
   */
  canvases: CanvasVariant[];
  /** The region that the component draws in, in canvas pixels. */
  region: box.Box;
  /**
   * How far past its region the loop clears. The component draws only in its region.
   */
  overscan?: xy.XY;
  /**
   * Returns the boxes in canvas pixels that changed since the key last drew. The loop
   * calls it in the frame that draws the request, so a change after the request counts.
   * Absent, the region and its overscan changed.
   */
  damage?: () => box.Box[];
  /** Draws the component. See {@link Renderer}. */
  render: Renderer;
  /** Why the component asks to draw. Render stats record it for each frame. */
  reason?: RenderReason;
}

/** What a key last drew on one canvas. */
interface Drawn {
  /** The region of the request, grown by its overscan. */
  box: box.Box;
  request: Request;
}

/** What a key last drew, by canvas. */
type DrawnByCanvas = Map<CanvasVariant, Drawn>;

const drawnBox = (req: Request): box.Box =>
  draw2d.applyOverScan(req.region, req.overscan ?? xy.ZERO);

export const priorityZ = z.enum(["high", "low"]);
export type Priority = z.infer<typeof priorityZ>;

/**
 * @returns the priority of a request that draws for reason. New data can wait for a
 * later frame. A change to the layout or a tool, such as a hover, cannot.
 */
export const priorityOf = (reason: RenderReason): Priority =>
  reason === "data" ? "low" : "high";

/**
 * The share of the frame interval that the renders of a frame may take. The rest is
 * for the work that the worker does between frames, such as reading new data.
 */
const BUDGET_SHARE = 0.75;

/**
 * The frame interval that the budget assumes, in milliseconds, until the loop has seen
 * two frames in a row: that of a 120 Hz display. Until then, a display of up to 120 Hz
 * gets a budget within its frame. A frame that probes for a faster display also takes
 * the budget of this interval.
 */
const FIRST_INTERVAL = 1000 / 120;

/**
 * The longest frame interval that the budget uses, in milliseconds: that of a 60 Hz
 * display. Frames slower than this come from slow drawing as often as from the
 * display, and a budget that grew with them would keep the frames slow.
 */
const MAX_INTERVAL = 1000 / 60;

/**
 * The longest gap between two frames, in milliseconds, that can raise an interval the
 * loop has learned: two frames of a 60 Hz display. A longer gap comes from a pause,
 * such as a hidden tab, and not from the display.
 */
const MAX_RAISE_GAP = 2 * MAX_INTERVAL;

/**
 * How often, in milliseconds, the loop learns the frame interval again from the gaps it
 * saw, so that a slower display gets its longer budget. While the interval is longer
 * than that of a 120 Hz display, the first frame of each period takes the budget of a
 * 120 Hz display: under load, a frame that fills a longer budget on a faster display
 * misses the next refresh, so the loop would never see the shorter interval.
 */
const PERIOD = 1000;

const CANVAS_BITS: Record<CanvasVariant, number> = {
  gl: 1,
  lower2d: 2,
  upper2d: 4,
  overlay2d: 8,
};

// canvasSet returns one number for each set of canvases.
const canvasSet = (canvases: CanvasVariant[]): number =>
  canvases.reduce((set, c) => set | CANVAS_BITS[c], 0);

// A replaced key keeps its place in the map, so it keeps its age.
const add = (requests: Map<string, Request>, req: Request): void => {
  const existing = requests.get(req.key);
  if (existing == null) {
    requests.set(req.key, req);
    return;
  }
  const kept = req.canvases.length >= existing.canvases.length ? req : existing;
  const priority =
    req.priority === "high" || existing.priority === "high" ? "high" : "low";
  requests.set(req.key, kept.priority === priority ? kept : { ...kept, priority });
};

interface LoopParams {
  handleError: status.ErrorHandler;
  /** Clears region on each of canvases. */
  clear: (region: box.Box, canvases: CanvasVariant[]) => void;
  /** Clips draws on each of canvases to boxes until the returned destructor runs. */
  clip: (boxes: box.Box[], canvases: CanvasVariant[]) => destructor.Destructor;
  afterRender?: () => void;
  /** Runs after every frame, even an empty one, with the canvases that it drew on. */
  present?: (drawn: Set<CanvasVariant>) => void;
  /** Records each frame while its stats are on. */
  stats?: Stats;
  /**
   * The clock that times each render and the stats, in milliseconds. It must be the
   * clock of the timestamps that requestAnimationFrame gives.
   */
  now?: () => number;
}

/**
 * Implements the main rendering loop for Synnax's Aether components, accepting requests
 * into a queue and rendering them in sync with the browser animation frame. The loop
 * asks for an animation frame only while it has work, so an idle view costs nothing.
 *
 * The loop clears, and components only draw. In the frame that draws a request, it
 * clears what the key last drew on the canvases of the request, and the damage of the
 * request in its region and overscan. It clears every request of a frame before it
 * draws any, and clips each render to its damage in its region. A request whose damage
 * misses its region does not draw.
 *
 * A frame draws every high request. It then draws low requests, oldest first, while the
 * time that their last renders on the same canvases took keeps the frame within its
 * budget, and always at least one. The rest wait for a later frame, ahead of newer
 * requests, and keep what they drew until then. The budget is three quarters of the
 * shortest time between two frames in a row, from the timestamps that
 * requestAnimationFrame gives, and at most that of a 60 Hz display. Until the loop has
 * seen two frames in a row, it assumes a 120 Hz display. Each second, it learns the
 * interval again, so a slower display gets a longer budget. While the interval is
 * longer than that of a 120 Hz display, one frame each second takes the budget of a
 * 120 Hz display, so that the loop sees a shorter interval when there is one.
 */
export class Loop {
  /** Stores the current requests for rendering. */
  private readonly requests = new Map<string, Request>();
  /** Stores the requests that draw on the GL canvas while the context is lost. */
  private readonly held = new Map<string, Request>();
  /** Stores what each key last drew, to clear it in the frame that draws the key. */
  private readonly drawn = new Map<string, DrawnByCanvas>();
  /** Stores what each removed key last drew, to clear it in the next frame. */
  private removed: DrawnByCanvas[] = [];
  /**
   * Stores the CPU time of the last render of each key on each set of canvases, in
   * milliseconds.
   */
  private readonly costs = new Map<string, Map<number, number>>();
  /**
   * The shortest time between the timestamps of two frames in a row, in milliseconds,
   * and at most MAX_INTERVAL, or null until the loop has seen two frames in a row. The
   * display's refresh interval is the shortest time that can pass between two frames.
   * A shorter gap lowers it at once, and a longer one raises it at the end of a period.
   */
  private interval: number | null = null;
  /** The shortest gap that counted since the start of the period, or null. */
  private seen: number | null = null;
  /**
   * The timestamp of the frame that started the period: the frame that learned the
   * interval, or the first frame after a period ended.
   */
  private learned = 0;
  /** The timestamp of the last frame, when it asked for the next one. */
  private lastFrame: number | null = null;
  /**
   * The time from the timestamp of the last frame to its end. A frame that ends past
   * one refresh interval puts two intervals or more before the next frame, so a gap
   * longer than the interval counts only when the frame before it ended in the first
   * half of the gap.
   */
  private lastLength = 0;
  private readonly clear: (region: box.Box, canvases: CanvasVariant[]) => void;
  private readonly clip: LoopParams["clip"];
  /** A callback to run after each render call. */
  private readonly afterRender?: () => void;
  private readonly present?: (drawn: Set<CanvasVariant>) => void;
  private readonly stats: Stats;
  private readonly now: () => number;
  /** Reports an error that a render throws. */
  private readonly handleError: status.ErrorHandler;
  /**
   * True from a call to requestAnimationFrame until its frame ends. A wake during the
   * frame does nothing, so the frame asks again for any work left when it ends.
   */
  private scheduled = false;
  private _glLost = false;

  constructor({
    afterRender,
    present,
    stats = new Stats(),
    now = () => performance.now(),
    handleError,
    clear,
    clip,
  }: LoopParams) {
    this.clear = clear;
    this.clip = clip;
    this.afterRender = afterRender;
    this.present = present;
    this.stats = stats;
    this.now = now;
    this.handleError = handleError;
  }

  /**
   * While true, the loop holds back afterRender and every request that draws on the GL
   * canvas. Set it while the WebGL context is lost. Setting it false draws the held
   * requests in the next frame.
   */
  get glLost(): boolean {
    return this._glLost;
  }

  set glLost(lost: boolean) {
    this._glLost = lost;
    if (!lost && this.held.size > 0) this.wake();
  }

  /**
   * Asks for a frame that presents work done outside the loop, such as a resize. Calls
   * made while a frame is scheduled do nothing.
   */
  wake(): void {
    if (this.scheduled) return;
    this.scheduled = true;
    requestAnimationFrame(this.frame);
  }

  /**
   * Sets a new request in the queue according to a set of rules:
   *
   * 1. If no request with the same key exists, add the request to the queue.
   * 2. If a request with the same key exists, keep the one that draws on more canvases,
   * or the new one when they draw on as many, at the higher of their two priorities.
   */
  set(req: Request): void {
    if (req.reason != null && this.stats.enabled)
      this.stats.addReason(req.key, req.reason);
    add(this.requests, req);
    this.wake();
  }

  /**
   * Forgets key, and drops its request. The next frame clears what key last drew, and
   * draws again each key that drew where it cleared. Call it when a component leaves
   * the canvas: it hides, or it is deleted.
   */
  remove(key: string): void {
    this.requests.delete(key);
    this.held.delete(key);
    this.costs.delete(key);
    const drawn = this.drawn.get(key);
    if (drawn == null) return;
    this.drawn.delete(key);
    this.removed.push(drawn);
    this.wake();
  }

  private render(budget: number): void {
    const { requests, held, stats } = this;
    const removed = this.removed;
    this.removed = [];
    if (!this.glLost && held.size > 0) {
      // The held requests waited longest, so they go first.
      const merged = new Map(held);
      for (const req of requests.values()) add(merged, req);
      requests.clear();
      for (const [key, req] of merged) requests.set(key, req);
      held.clear();
    }
    const forced = new Set<string>();
    for (const r of removed) this.redrawUnder(r, forced);
    this.holdLost();
    const frame = this.take(forced, budget);
    // Each key under the old box of a moved request joins the frame, as the frame
    // clears that box. A key that joins can have moved too, and the loop visits the
    // keys that join while it runs.
    for (const req of frame.values()) {
      const gone = this.moved(req);
      if (gone.size === 0) continue;
      this.redrawUnder(gone, forced);
      this.holdLost();
      for (const key of forced) {
        const joined = requests.get(key);
        if (joined != null) frame.set(key, joined);
      }
    }
    const drawn = new Set<CanvasVariant>();
    for (const req of frame.values()) for (const c of req.canvases) drawn.add(c);
    for (const r of removed) for (const c of r.keys()) drawn.add(c);
    if (frame.size > 0 || removed.length > 0) {
      const timed = stats.enabled;
      if (timed) stats.beginFrame(this.now());
      // A render that asks for a frame gets the next one.
      for (const req of frame.values()) requests.delete(req.key);
      try {
        const damage = new Map<string, box.Box[] | null>();
        for (const req of frame.values())
          damage.set(req.key, this.damageOf(req, forced));
        for (const r of removed)
          for (const [c, { box: b }] of r) this.clearRegion(b, [c]);
        this.clearRequests(frame, damage);
        this.renderSync(frame, damage, timed);
      } finally {
        if (timed) stats.endFrame(this.now(), frame.size, requests.size);
      }
      if (!this.glLost) this.afterRender?.();
    } else if (stats.enabled) stats.idleFrame();
    this.present?.(drawn);
  }

  // holdLost holds each pending request that draws on the GL canvas while the GL
  // context is lost, until the context is restored.
  private holdLost(): void {
    if (!this.glLost) return;
    for (const [key, req] of this.requests) {
      if (!req.canvases.includes("gl")) continue;
      add(this.held, req);
      this.requests.delete(key);
    }
  }

  // take picks the requests that a frame draws: every high request and every forced
  // key, then low requests in the order they were queued while their costs keep the
  // frame within its budget, and at least one. It picks before the frame clears
  // anything, so a request that waits keeps what it drew.
  private take(forced: Set<string>, budget: number): Map<string, Request> {
    const frame = new Map<string, Request>();
    const low: Request[] = [];
    let elapsed = 0;
    for (const req of this.requests.values()) {
      if (req.priority === "low" && !forced.has(req.key)) {
        low.push(req);
        continue;
      }
      frame.set(req.key, req);
      elapsed += this.cost(req);
    }
    for (let i = 0; i < low.length; i++) {
      const cost = this.cost(low[i]);
      if (i > 0 && elapsed + cost > budget) break;
      frame.set(low[i].key, low[i]);
      elapsed += cost;
    }
    return frame;
  }

  // cost returns the time of the last render of the key of req on the canvases of req.
  // When the key has not drawn on those canvases, it returns the longest time of the
  // key, or 0 for a key that has not drawn.
  private cost(req: Request): number {
    const bySet = this.costs.get(req.key);
    if (bySet == null) return 0;
    const last = bySet.get(canvasSet(req.canvases));
    if (last != null) return last;
    let longest = 0;
    for (const c of bySet.values()) longest = Math.max(longest, c);
    return longest;
  }

  // moved returns the boxes that the key of req last drew on the canvases of req and
  // no longer covers, which clearRequests clears.
  private moved(req: Request): DrawnByCanvas {
    const gone: DrawnByCanvas = new Map();
    const byCanvas = this.drawn.get(req.key);
    if (byCanvas == null) return gone;
    const next = drawnBox(req);
    for (const c of req.canvases) {
      const last = byCanvas.get(c);
      if (last != null && !box.equals(last.box, next)) gone.set(c, last);
    }
    return gone;
  }

  // redrawUnder asks again for each key that drew in a box that this frame clears and
  // no key covers any more, on the same canvas: what a removed key drew, or the old box
  // of a moved request. It adds the key to forced, so the key draws in this frame
  // unless it waits for the GL context. A key asks again with the request it drew last,
  // whose box does not move. A request of the key that is already pending or held and
  // draws on that canvas is newer, so it stays, and it can have moved.
  private redrawUnder(cleared: DrawnByCanvas, forced: Set<string>): void {
    for (const [key, byCanvas] of this.drawn)
      for (const [c, { box: b, request }] of byCanvas) {
        const gone = cleared.get(c);
        if (gone == null || box.areaIsZero(box.intersection(gone.box, b))) continue;
        forced.add(key);
        if (
          this.requests.get(key)?.canvases.includes(c) ||
          this.held.get(key)?.canvases.includes(c)
        )
          continue;
        this.requests.set(key, request);
      }
  }

  // damageOf returns the boxes that req clears, in its region and overscan, or null
  // when it clears all of it: a key with no damage, or that draws for the first time,
  // moved, or draws again because the frame clears under it. The loop calls the damage
  // of req even then, so the component takes its changes in each frame that draws it.
  private damageOf(req: Request, forced: Set<string>): box.Box[] | null {
    const whole = drawnBox(req);
    let asked: box.Box[] | undefined;
    try {
      asked = req.damage?.();
    } catch (e) {
      this.handleError(e, "Failed to find the damage of a render");
    }
    if (
      asked == null ||
      forced.has(req.key) ||
      !this.drawn.has(req.key) ||
      this.moved(req).size > 0
    )
      return null;
    return asked
      .map((b) => box.intersection(b, whole))
      .filter((b) => !box.areaIsZero(b));
  }

  // clearRequests clears, on each canvas of each request, what its key last drew there
  // and the damage of the request. A canvas the request does not name keeps what the
  // key drew there, as a request from a tool draws only the upper 2D canvas.
  private clearRequests(
    frame: Map<string, Request>,
    damage: Map<string, box.Box[] | null>,
  ): void {
    for (const req of frame.values()) {
      const next = drawnBox(req);
      let byCanvas = this.drawn.get(req.key);
      if (byCanvas == null) {
        byCanvas = new Map();
        this.drawn.set(req.key, byCanvas);
      }
      for (const c of req.canvases) {
        const last = byCanvas.get(c);
        if (last != null && !box.equals(last.box, next))
          this.clearRegion(last.box, [c]);
        byCanvas.set(c, { box: next, request: req });
      }
      for (const b of damage.get(req.key) ?? [next]) this.clearRegion(b, req.canvases);
    }
  }

  // clearRegion reports a clear that throws, so the frame still draws and ends, and the
  // loop does not try the same clear again on each frame.
  private clearRegion(region: box.Box, canvases: CanvasVariant[]): void {
    try {
      this.clear(region, canvases);
    } catch (e) {
      this.handleError(e, "Failed to clear render");
    }
  }

  // renderSync draws each request of the frame inside its damage in its region, and
  // keeps the time its render took, so a later frame can tell how much of its budget
  // the key needs. A request whose damage misses its region draws nothing. A request
  // that draws its whole region always draws, as its render can have side effects.
  private renderSync(
    frame: Map<string, Request>,
    damage: Map<string, box.Box[] | null>,
    timed: boolean,
  ): void {
    const { stats } = this;
    for (const req of frame.values()) {
      const asked = damage.get(req.key);
      const inside =
        asked == null
          ? [req.region]
          : asked
              .map((b) => box.intersection(b, req.region))
              .filter((b) => !box.areaIsZero(b));
      if (inside.length === 0) continue;
      const start = this.now();
      if (timed) stats.beginRequest(req.key);
      let unclip: destructor.Destructor | undefined;
      try {
        unclip = this.clip(inside, req.canvases);
        req.render(inside);
      } catch (e) {
        this.handleError(e, "Failed to render");
      } finally {
        unclip?.();
      }
      const cost = this.now() - start;
      let bySet = this.costs.get(req.key);
      if (bySet == null) {
        bySet = new Map();
        this.costs.set(req.key, bySet);
      }
      bySet.set(canvasSet(req.canvases), cost);
      if (timed) stats.endRequest(cost);
    }
  }

  /**
   * Whether the gap between two frames in a row counts toward the interval. A gap that
   * can raise the interval, and so the budget, counts only when the frame before it
   * ended in the first half of the gap. Once the loop has learned an interval, a gap
   * longer than MAX_RAISE_GAP does not raise it.
   */
  private counts(gap: number): boolean {
    if (this.interval != null && gap <= this.interval) return true;
    if (2 * this.lastLength > gap) return false;
    return this.interval == null || gap <= MAX_RAISE_GAP;
  }

  // frame takes the timestamp that requestAnimationFrame gives, which is on the same
  // clock as performance.now().
  private readonly frame = (time: number): void => {
    const gap = this.lastFrame == null ? 0 : time - this.lastFrame;
    if (gap > 0 && this.counts(gap)) {
      if (this.interval == null) this.learned = time;
      this.interval = Math.min(this.interval ?? MAX_INTERVAL, gap);
      this.seen = Math.min(this.seen ?? gap, gap);
    }
    let probe = false;
    if (this.interval != null && time - this.learned >= PERIOD) {
      if (this.seen != null) this.interval = Math.min(this.seen, MAX_INTERVAL);
      this.seen = null;
      this.learned = time;
      probe = this.interval > FIRST_INTERVAL;
    }
    const interval = this.interval ?? FIRST_INTERVAL;
    try {
      this.render(BUDGET_SHARE * (probe ? FIRST_INTERVAL : interval));
    } catch (e) {
      this.handleError(e, "Failed to render");
    }
    this.scheduled = false;
    this.lastFrame = null;
    if (this.requests.size === 0 && (this.glLost || this.held.size === 0)) return;
    this.wake();
    this.lastFrame = time;
    this.lastLength = this.now() - time;
  };
}
