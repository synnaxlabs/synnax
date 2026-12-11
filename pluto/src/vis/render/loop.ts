// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";

import type { status } from "@/status/aether";
import { draw2d } from "@/vis/draw2d";
import type { CanvasVariant } from "@/vis/render/context";
import type { RenderReason } from "@/vis/render/controller";
import { Stats } from "@/vis/render/stats";

/** Draws a component. The loop has already cleared what it drew before. */
export interface Renderer {
  (): void;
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
   * A priority ("high" or "low") for the render. High priority renders that have
   * an equal or greater number of canvases will replace low priority renders already
   * requested.
   */
  priority: Priority;
  /**
   * The canvases that the component draws on. The loop clears only these, so the
   * component must draw on no other canvas.
   */
  canvases: CanvasVariant[];
  /** The region that the component draws in, in canvas pixels. */
  region: box.Box;
  /** How far past its region the component draws. The loop clears it too. */
  overscan?: xy.XY;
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

export type Priority = "high" | "low";

const PRIORITY_ORDER: Record<Priority, number> = { high: 1, low: 0 };

const add = (requests: Map<string, Request>, req: Request): void => {
  const existing = requests.get(req.key);
  if (existing == null) requests.set(req.key, req);
  else {
    const priorityOK =
      PRIORITY_ORDER[req.priority] >= PRIORITY_ORDER[existing.priority];
    const canvasesOK = req.canvases.length >= existing.canvases.length;
    if (priorityOK && canvasesOK) requests.set(req.key, req);
  }
};

interface LoopParams {
  handleError: status.ErrorHandler;
  /** Clears region on each of canvases. */
  clear: (region: box.Box, canvases: CanvasVariant[]) => void;
  afterRender?: () => void;
  /** Runs after every frame, even an empty one, with the canvases that it drew on. */
  present?: (drawn: Set<CanvasVariant>) => void;
  /** Records each frame while its stats are on. */
  stats?: Stats;
  /** The clock of the stats, in milliseconds. */
  now?: () => number;
}

/**
 * Implements the main rendering loop for Synnax's Aether components, accepting requests
 * into a queue and rendering them in sync with the browser animation frame. The loop
 * asks for an animation frame only while it has work, so an idle view costs nothing.
 *
 * The loop clears, and components only draw. In the frame that draws a request, it
 * clears what the key last drew on the canvases of the request, and the region of the
 * request. It clears every request of a frame before it draws any.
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
  private readonly clear: (region: box.Box, canvases: CanvasVariant[]) => void;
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
  }: LoopParams) {
    this.clear = clear;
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
   * 2. If a request with the same key exists, replace it if the new request has a
   * greater or equal priority and a greater or equal number of canvases that are
   * being rendered to.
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
    const drawn = this.drawn.get(key);
    if (drawn == null) return;
    this.drawn.delete(key);
    this.removed.push(drawn);
    this.wake();
  }

  private render(): void {
    const { requests, held, stats } = this;
    const removed = this.removed;
    this.removed = [];
    if (!this.glLost && held.size > 0) {
      requests.forEach((req) => add(held, req));
      held.forEach((req, key) => requests.set(key, req));
      held.clear();
    }
    removed.forEach((r) => this.redrawUnder(r));
    this.moved().forEach((m) => this.redrawUnder(m));
    if (this.glLost)
      requests.forEach((req, key) => {
        if (!req.canvases.includes("gl")) return;
        add(held, req);
        requests.delete(key);
      });
    const drawn = new Set<CanvasVariant>();
    requests.forEach((req) => req.canvases.forEach((c) => drawn.add(c)));
    removed.forEach((r) => r.forEach((_, c) => drawn.add(c)));
    if (requests.size > 0 || removed.length > 0) {
      const timed = stats.enabled;
      if (timed) stats.beginFrame(this.now());
      try {
        removed.forEach((r) => r.forEach(({ box: b }, c) => this.clearRegion(b, [c])));
        this.clearRequests();
        this.renderSync(timed);
      } finally {
        if (timed) stats.endFrame(this.now(), requests.size);
      }
      requests.clear();
      if (!this.glLost) this.afterRender?.();
    } else if (stats.enabled) stats.idleFrame();
    this.present?.(drawn);
  }

  // moved returns, for each request that draws in this frame, the boxes that its key
  // last drew on its canvases and no longer covers, which clearRequests clears.
  private moved(): DrawnByCanvas[] {
    const moved: DrawnByCanvas[] = [];
    this.requests.forEach((req) => {
      const byCanvas = this.drawn.get(req.key);
      if (byCanvas == null || (this.glLost && req.canvases.includes("gl"))) return;
      const next = drawnBox(req);
      const gone: DrawnByCanvas = new Map();
      req.canvases.forEach((c) => {
        const last = byCanvas.get(c);
        if (last != null && !box.equals(last.box, next)) gone.set(c, last);
      });
      if (gone.size > 0) moved.push(gone);
    });
    return moved;
  }

  // redrawUnder asks again for each key that drew in a box that this frame clears and
  // no key covers any more, on the same canvas: what a removed key drew, or the old box
  // of a moved request. A key asks again with the request it drew last, whose box does
  // not move, so the redraws cannot cascade. A request of the key that is already
  // pending or held and draws on that canvas is newer, so it stays.
  private redrawUnder(cleared: DrawnByCanvas): void {
    this.drawn.forEach((byCanvas, key) =>
      byCanvas.forEach(({ box: b, request }, c) => {
        const gone = cleared.get(c);
        if (gone == null || box.areaIsZero(box.intersection(gone.box, b))) return;
        if (
          this.requests.get(key)?.canvases.includes(c) ||
          this.held.get(key)?.canvases.includes(c)
        )
          return;
        this.requests.set(key, request);
      }),
    );
  }

  // clearRequests clears, on each canvas of each request, what its key last drew there
  // and the region of the request. A canvas the request does not name keeps what the
  // key drew there, as a request from a tool draws only the upper 2D canvas.
  private clearRequests(): void {
    this.requests.forEach((req) => {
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
      this.clearRegion(next, req.canvases);
    });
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

  private renderSync(timed: boolean) {
    const { requests, stats } = this;
    requests.forEach((req) => {
      const start = timed ? this.now() : 0;
      if (timed) stats.beginRequest(req.key);
      try {
        req.render();
      } catch (e) {
        this.handleError(e, "Failed to render");
      }
      if (timed) stats.endRequest(this.now() - start);
    });
  }

  private readonly frame = (): void => {
    try {
      this.render();
    } catch (e) {
      this.handleError(e, "Failed to render");
    }
    this.scheduled = false;
    if (this.requests.size > 0 || (!this.glLost && this.held.size > 0)) this.wake();
  };
}
