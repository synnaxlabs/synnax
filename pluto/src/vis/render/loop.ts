// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { status } from "@/status/aether";
import type { CanvasVariant } from "@/vis/render/context";
import type { RenderReason } from "@/vis/render/controller";
import { Stats } from "@/vis/render/stats";

/**
 * Renders a component. It can return a cleanup, which runs before the next render with
 * the same key.
 */
export interface Renderer {
  (): Cleanup | void;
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
   * A list of canvases that the component is requesting to render to. This provides
   * information to cleanup functions about which canvases to clear. The component
   * should ONLY render to these canvases, otherwise the cleanup function may
   * unnecessarily clear canvases that should persist.
   */
  canvases: CanvasVariant[];
  /** Draws the component. See {@link Renderer}. */
  render: Renderer;
  /** Why the component asks to draw. Render stats record it for each frame. */
  reason?: RenderReason;
}

/**
 * Erases what a render drew. It receives the next request for the same key, narrowed to
 * the canvases of that request that the render drew on.
 */
export type Cleanup = (req: Request) => void;

interface PendingCleanup {
  cleanup: Cleanup;
  /** The canvases that the cleanup has not cleaned yet. */
  canvases: CanvasVariant[];
}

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
 */
export class Loop {
  /** Stores the current requests for rendering. */
  private readonly requests = new Map<string, Request>();
  /** Stores the requests that draw on the GL canvas while the context is lost. */
  private readonly held = new Map<string, Request>();
  /** Stores render cleanup functions for clearing canvases and other resources. */
  private readonly cleanups = new Map<string, PendingCleanup[]>();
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
  }: LoopParams) {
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
   * Asks for a frame that presents work done outside the loop, such as an erase or a
   * resize. Calls made while a frame is scheduled do nothing.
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

  private render(): void {
    const { requests, held, stats } = this;
    if (this.glLost)
      requests.forEach((req, key) => {
        if (!req.canvases.includes("gl")) return;
        add(held, req);
        requests.delete(key);
      });
    else if (held.size > 0) {
      requests.forEach((req) => add(held, req));
      held.forEach((req, key) => requests.set(key, req));
      held.clear();
    }
    const drawn = new Set<CanvasVariant>();
    requests.forEach((req) => req.canvases.forEach((c) => drawn.add(c)));
    if (requests.size > 0) {
      const timed = stats.enabled;
      if (timed) stats.beginFrame(this.now());
      try {
        this.runCleanupsSync();
        this.renderSync(timed);
      } finally {
        if (timed) stats.endFrame(this.now(), requests.size);
      }
      requests.clear();
      if (!this.glLost) this.afterRender?.();
    } else if (stats.enabled) stats.idleFrame();
    this.present?.(drawn);
  }

  private runCleanupsSync(): void {
    const { cleanups, requests } = this;
    requests.forEach((req, key) => {
      const pending = cleanups.get(key);
      if (pending == null) return;
      const left: PendingCleanup[] = [];
      pending.forEach(({ cleanup, canvases }) => {
        const cleaned = canvases.filter((c) => req.canvases.includes(c));
        if (cleaned.length > 0)
          try {
            cleanup({ ...req, canvases: cleaned });
          } catch (e) {
            this.handleError(e, "Failed to clean up render");
          }
        const rest = canvases.filter((c) => !req.canvases.includes(c));
        if (rest.length > 0) left.push({ cleanup, canvases: rest });
      });
      if (left.length > 0) cleanups.set(key, left);
      else cleanups.delete(key);
    });
  }

  private renderSync(timed: boolean) {
    const { requests, stats } = this;
    requests.forEach((req) => {
      const start = timed ? this.now() : 0;
      if (timed) stats.beginRequest(req.key);
      try {
        const cleanup = req.render();
        if (cleanup != null)
          this.cleanups.set(req.key, [
            ...(this.cleanups.get(req.key) ?? []),
            { cleanup, canvases: req.canvases },
          ]);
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
