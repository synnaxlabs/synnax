// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const REGION = box.construct(0, 0, 100, 100);
const MOVED = box.construct(50, 0, 100, 100);

const create = () => {
  const afterRender = vi.fn();
  const clear = vi.fn<(region: box.Box, canvases: render.CanvasVariant[]) => void>();
  const present = vi.fn<(drawn: Set<render.CanvasVariant>) => void>();
  const handleError = vi.fn();
  const loop = new render.Loop({ afterRender, clear, present, handleError });
  return { loop, afterRender, clear, present, handleError };
};

const request = (
  key: string,
  canvases: render.CanvasVariant[],
  region: box.Box = REGION,
): render.Request & { render: ReturnType<typeof vi.fn> } => ({
  key,
  priority: "high",
  canvases,
  region,
  render: vi.fn(() => {}),
});

/** The clears of a loop that meet b on canvas, in call order. */
const clearsMeeting = (
  clear: ReturnType<typeof create>["clear"],
  b: box.Box,
  canvas: render.CanvasVariant,
): number[] =>
  clear.mock.calls.flatMap(([region, canvases], i) =>
    canvases.includes(canvas) && !box.areaIsZero(box.intersection(region, b))
      ? [clear.mock.invocationCallOrder[i]]
      : [],
  );

describe("Loop", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["requestAnimationFrame"] });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  describe("scheduling", () => {
    it("should ask for no frame before it has a request", () => {
      create();
      expect(vi.getTimerCount()).toBe(0);
    });

    it("should ask for one frame for every request set before it", () => {
      const { loop } = create();
      loop.set(request("plot", ["gl"]));
      loop.set(request("diagram", ["lower2d"]));
      expect(vi.getTimerCount()).toBe(1);
    });

    it("should stop asking for frames once it has drawn its requests", () => {
      const { loop } = create();
      const plot = request("plot", ["gl"]);
      loop.set(plot);
      vi.advanceTimersToNextFrame();
      expect(vi.getTimerCount()).toBe(0);
      for (let i = 0; i < 10; i++) vi.advanceTimersToNextFrame();
      expect(plot.render).toHaveBeenCalledOnce();
    });

    it("should draw a request set after it went idle", () => {
      const { loop } = create();
      loop.set(request("plot", ["gl"]));
      vi.advanceTimersToNextFrame();
      const diagram = request("diagram", ["lower2d"]);
      loop.set(diagram);
      vi.advanceTimersToNextFrame();
      expect(diagram.render).toHaveBeenCalledOnce();
    });

    it("should draw a request set after its frame drew in the next frame", () => {
      const diagram = request("diagram", ["lower2d"]);
      let loop: render.Loop | null = null;
      const afterRender = vi.fn(() => {
        if (diagram.render.mock.calls.length === 0) loop?.set(diagram);
      });
      loop = new render.Loop({ afterRender, clear: vi.fn(), handleError: vi.fn() });
      loop.set(request("plot", ["gl"]));
      vi.advanceTimersToNextFrame();
      expect(diagram.render).not.toHaveBeenCalled();
      vi.advanceTimersToNextFrame();
      expect(diagram.render).toHaveBeenCalledOnce();
    });

    it("should ask for no frame while it only holds GL requests", () => {
      const { loop } = create();
      loop.glLost = true;
      loop.set(request("plot", ["gl"]));
      vi.advanceTimersToNextFrame();
      expect(vi.getTimerCount()).toBe(0);
    });

    it("should draw the held GL requests once the context is back", () => {
      const { loop } = create();
      const plot = request("plot", ["gl"]);
      loop.glLost = true;
      loop.set(plot);
      vi.advanceTimersToNextFrame();
      loop.glLost = false;
      vi.advanceTimersToNextFrame();
      expect(plot.render).toHaveBeenCalledOnce();
    });

    it("should draw the held GL requests when a frame ends the loss", () => {
      const { loop } = create();
      const plot = request("plot", ["gl"]);
      loop.glLost = true;
      loop.set(plot);
      vi.advanceTimersToNextFrame();
      const diagram = request("diagram", ["lower2d"]);
      diagram.render.mockImplementation(() => {
        loop.glLost = false;
      });
      loop.set(diagram);
      vi.advanceTimersToNextFrame();
      vi.advanceTimersToNextFrame();
      expect(plot.render).toHaveBeenCalledOnce();
    });

    it("should run one frame with no request on a wake", () => {
      const present = vi.fn();
      const loop = new render.Loop({ present, clear: vi.fn(), handleError: vi.fn() });
      loop.wake();
      loop.wake();
      vi.advanceTimersToNextFrame();
      vi.advanceTimersToNextFrame();
      expect(present).toHaveBeenCalledExactlyOnceWith(new Set());
    });
  });

  describe("while the GL context is lost", () => {
    it("should hold back only the requests that draw on the GL canvas", () => {
      const { loop } = create();
      const plot = request("plot", ["upper2d", "gl"]);
      const diagram = request("diagram", ["upper2d", "lower2d"]);
      loop.glLost = true;
      loop.set(plot);
      loop.set(diagram);
      vi.advanceTimersToNextFrame();
      expect(plot.render).not.toHaveBeenCalled();
      expect(diagram.render).toHaveBeenCalledOnce();
    });

    it("should not call afterRender", () => {
      const { loop, afterRender } = create();
      loop.glLost = true;
      loop.set(request("diagram", ["lower2d"]));
      vi.advanceTimersToNextFrame();
      expect(afterRender).not.toHaveBeenCalled();
    });

    it("should keep what a held request last drew until it draws", () => {
      const { loop, clear } = create();
      loop.set(request("plot", ["gl"]));
      vi.advanceTimersToNextFrame();
      clear.mockClear();
      loop.glLost = true;
      loop.set(request("plot", ["gl"], MOVED));
      vi.advanceTimersToNextFrame();
      expect(clear).not.toHaveBeenCalled();
    });

    it("should render a 2D request for the key of a held request", () => {
      const { loop } = create();
      loop.glLost = true;
      const held = request("plot", ["upper2d", "lower2d", "gl"]);
      loop.set(held);
      vi.advanceTimersToNextFrame();
      const tool = { ...request("plot", ["upper2d"]), priority: "low" as const };
      loop.set(tool);
      vi.advanceTimersToNextFrame();
      expect(tool.render).toHaveBeenCalledOnce();
      expect(held.render).not.toHaveBeenCalled();
    });
  });

  describe("once the GL context is restored", () => {
    it("should render a held request after a 2D request for its key", () => {
      const { loop } = create();
      loop.glLost = true;
      const held = request("plot", ["upper2d", "lower2d", "gl"]);
      loop.set(held);
      vi.advanceTimersToNextFrame();
      loop.set({ ...request("plot", ["upper2d"]), priority: "low" });
      vi.advanceTimersToNextFrame();
      expect(held.render).not.toHaveBeenCalled();
      loop.glLost = false;
      vi.advanceTimersToNextFrame();
      expect(held.render).toHaveBeenCalledOnce();
    });

    it("should clear each canvas where its key last drew on that canvas", () => {
      const { loop, clear } = create();
      loop.set(request("plot", ["upper2d", "lower2d", "gl"]));
      vi.advanceTimersToNextFrame();
      loop.glLost = true;
      loop.set(request("plot", ["upper2d", "lower2d", "gl"], MOVED));
      vi.advanceTimersToNextFrame();
      loop.set({ ...request("plot", ["upper2d"], MOVED), priority: "low" });
      vi.advanceTimersToNextFrame();
      clear.mockClear();
      loop.glLost = false;
      vi.advanceTimersToNextFrame();
      expect(clear.mock.calls).toEqual([
        [REGION, ["lower2d"]],
        [REGION, ["gl"]],
        [MOVED, ["upper2d", "lower2d", "gl"]],
      ]);
    });

    it("should clear and draw each held request", () => {
      const { loop, afterRender, clear } = create();
      loop.set(request("plot", ["gl"]));
      vi.advanceTimersToNextFrame();
      loop.glLost = true;
      const held = request("plot", ["gl"], MOVED);
      loop.set(held);
      vi.advanceTimersToNextFrame();
      expect(held.render).not.toHaveBeenCalled();
      clear.mockClear();
      loop.glLost = false;
      vi.advanceTimersToNextFrame();
      expect(clear.mock.calls).toEqual([
        [REGION, ["gl"]],
        [MOVED, ["gl"]],
      ]);
      expect(held.render).toHaveBeenCalledOnce();
      expect(afterRender).toHaveBeenCalledTimes(2);
    });
  });

  describe("clearing", () => {
    it("should clear the region of a request, grown by its overscan, on its canvases", () => {
      const { loop, clear } = create();
      loop.set({ ...request("plot", ["lower2d", "gl"]), overscan: xy.construct(5, 5) });
      vi.advanceTimersToNextFrame();
      expect(clear).toHaveBeenCalledExactlyOnceWith(box.construct(-5, -5, 110, 110), [
        "lower2d",
        "gl",
      ]);
    });

    it("should clear every request of a frame before it draws any", () => {
      const { loop, clear } = create();
      const plot = request("plot", ["gl"]);
      const diagram = request("diagram", ["lower2d"], MOVED);
      loop.set(plot);
      loop.set(diagram);
      vi.advanceTimersToNextFrame();
      const lastClear = Math.max(...clear.mock.invocationCallOrder);
      expect(plot.render.mock.invocationCallOrder[0]).toBeGreaterThan(lastClear);
      expect(diagram.render.mock.invocationCallOrder[0]).toBeGreaterThan(lastClear);
    });

    it("should clear the old and the new box of a moved request in the frame that draws it", () => {
      const { loop, clear } = create();
      loop.set(request("plot", ["lower2d"]));
      vi.advanceTimersToNextFrame();
      clear.mockClear();
      loop.set(request("plot", ["lower2d"], MOVED));
      expect(clear).not.toHaveBeenCalled();
      vi.advanceTimersToNextFrame();
      expect(clear.mock.calls).toEqual([
        [REGION, ["lower2d"]],
        [MOVED, ["lower2d"]],
      ]);
    });

    it("should clear the box of a request once when it did not move", () => {
      const { loop, clear } = create();
      loop.set(request("plot", ["lower2d"]));
      vi.advanceTimersToNextFrame();
      clear.mockClear();
      loop.set(request("plot", ["lower2d"]));
      vi.advanceTimersToNextFrame();
      expect(clear.mock.calls).toEqual([[REGION, ["lower2d"]]]);
    });

    describe("the old box of a moved request", () => {
      const DRAWER = box.construct(0, 0, 200, 100);
      const SHRUNK = box.construct(0, 0, 150, 100);
      const PLOT = box.construct(200, 0, 200, 100);
      const GROWN = box.construct(150, 0, 250, 100);

      it("should draw again a key that drew there, after the clear", () => {
        const { loop, clear } = create();
        loop.set(request("drawer", ["lower2d"], DRAWER));
        loop.set(request("plot", ["lower2d"], PLOT));
        const apart = request("apart", ["lower2d"], box.construct(0, 200, 100, 100));
        loop.set(apart);
        const otherCanvas = request("other", ["gl"], GROWN);
        loop.set(otherCanvas);
        vi.advanceTimersToNextFrame();
        const grown = request("plot", ["lower2d"], GROWN);
        loop.set(grown);
        vi.advanceTimersToNextFrame();
        clear.mockClear();
        loop.set(request("drawer", ["lower2d"], SHRUNK));
        vi.advanceTimersToNextFrame();
        expect(grown.render).toHaveBeenCalledTimes(2);
        const lastClear = Math.max(...clearsMeeting(clear, GROWN, "lower2d"));
        expect(Math.max(...grown.render.mock.invocationCallOrder)).toBeGreaterThan(
          lastClear,
        );
        expect(apart.render).toHaveBeenCalledOnce();
        expect(otherCanvas.render).toHaveBeenCalledOnce();
        expect(vi.getTimerCount()).toBe(0);
      });

      it("should keep the request that a key under it set for the same frame", () => {
        const { loop } = create();
        loop.set(request("drawer", ["lower2d"], DRAWER));
        const plot = request("plot", ["lower2d"], PLOT);
        loop.set(plot);
        vi.advanceTimersToNextFrame();
        const grown = request("plot", ["lower2d"], GROWN);
        loop.set(request("drawer", ["lower2d"], SHRUNK));
        loop.set(grown);
        vi.advanceTimersToNextFrame();
        expect(plot.render).toHaveBeenCalledOnce();
        expect(grown.render).toHaveBeenCalledOnce();
      });

      it("should draw again the keys under a held request only when it draws", () => {
        const { loop } = create();
        loop.set(request("plot", ["gl"]));
        const below = request("below", ["gl"], MOVED);
        loop.set(below);
        vi.advanceTimersToNextFrame();
        loop.glLost = true;
        loop.set(request("plot", ["gl"], box.construct(200, 0, 100, 100)));
        vi.advanceTimersToNextFrame();
        expect(below.render).toHaveBeenCalledOnce();
        loop.glLost = false;
        vi.advanceTimersToNextFrame();
        expect(below.render).toHaveBeenCalledTimes(2);
      });
    });

    it("should keep the old box on each canvas that a request does not name", () => {
      const { loop, clear } = create();
      loop.set(request("plot", ["upper2d", "lower2d"]));
      vi.advanceTimersToNextFrame();
      clear.mockClear();
      loop.set({ ...request("plot", ["upper2d"], MOVED), priority: "low" });
      vi.advanceTimersToNextFrame();
      expect(clear.mock.calls).toEqual([
        [REGION, ["upper2d"]],
        [MOVED, ["upper2d"]],
      ]);
      clear.mockClear();
      loop.set(request("plot", ["upper2d", "lower2d"], MOVED));
      vi.advanceTimersToNextFrame();
      expect(clear.mock.calls).toEqual([
        [REGION, ["lower2d"]],
        [MOVED, ["upper2d", "lower2d"]],
      ]);
    });

    it("should report a clear that throws and still draw the requests of its frame", () => {
      const { loop, clear, handleError } = create();
      const err = new Error("boom");
      clear.mockImplementation(() => {
        throw err;
      });
      const plot = request("plot", ["gl"]);
      loop.set(plot);
      vi.advanceTimersToNextFrame();
      expect(handleError).toHaveBeenCalledExactlyOnceWith(
        err,
        "Failed to clear render",
      );
      expect(plot.render).toHaveBeenCalledOnce();
      expect(vi.getTimerCount()).toBe(0);
    });

    it("should report a removal clear that throws and still draw the requests of its frame", () => {
      const { loop, clear, handleError } = create();
      loop.set(request("hidden", ["lower2d"]));
      vi.advanceTimersToNextFrame();
      const err = new Error("boom");
      clear.mockImplementation(() => {
        throw err;
      });
      const shown = request("shown", ["gl"]);
      loop.remove("hidden");
      loop.set(shown);
      vi.advanceTimersToNextFrame();
      expect(handleError).toHaveBeenCalledTimes(2);
      expect(handleError).toHaveBeenCalledWith(err, "Failed to clear render");
      expect(shown.render).toHaveBeenCalledOnce();
      expect(vi.getTimerCount()).toBe(0);
    });

    it("should draw neither of two plots when the other draws, with their clears 1 px apart", () => {
      const { loop } = create();
      const overscan = xy.construct(5, 5);
      const left = { ...request("left", ["gl"]), overscan };
      const right = {
        ...request("right", ["gl"], box.construct(101, 0, 100, 100)),
        overscan,
      };
      loop.set(left);
      loop.set(right);
      vi.advanceTimersToNextFrame();
      for (let i = 0; i < 10; i++) {
        loop.set({ ...left, render: vi.fn() });
        vi.advanceTimersToNextFrame();
      }
      expect(right.render).toHaveBeenCalledOnce();
    });
  });

  describe("remove", () => {
    it("should clear what a removed key drew once, in the next frame", () => {
      const { loop, clear } = create();
      loop.set(request("plot", ["lower2d", "gl"]));
      vi.advanceTimersToNextFrame();
      clear.mockClear();
      loop.remove("plot");
      expect(clear).not.toHaveBeenCalled();
      vi.advanceTimersToNextFrame();
      vi.advanceTimersToNextFrame();
      expect(clear.mock.calls).toEqual([
        [REGION, ["lower2d"]],
        [REGION, ["gl"]],
      ]);
      expect(vi.getTimerCount()).toBe(0);
    });

    it("should present the canvases that a removal cleared", () => {
      const { loop, present } = create();
      loop.set(request("plot", ["lower2d", "gl"]));
      vi.advanceTimersToNextFrame();
      present.mockClear();
      loop.remove("plot");
      vi.advanceTimersToNextFrame();
      expect(present).toHaveBeenCalledExactlyOnceWith(new Set(["lower2d", "gl"]));
    });

    it("should ask for no frame to remove a key that never drew", () => {
      const { loop } = create();
      loop.remove("plot");
      expect(vi.getTimerCount()).toBe(0);
    });

    it("should drop the request of a removed key", () => {
      const { loop, clear } = create();
      const plot = request("plot", ["gl"]);
      loop.set(plot);
      loop.remove("plot");
      vi.advanceTimersToNextFrame();
      expect(plot.render).not.toHaveBeenCalled();
      expect(clear).not.toHaveBeenCalled();
    });

    it("should drop the held request of a removed key", () => {
      const { loop } = create();
      loop.set(request("plot", ["gl"]));
      vi.advanceTimersToNextFrame();
      loop.glLost = true;
      const held = request("plot", ["gl"]);
      loop.set(held);
      vi.advanceTimersToNextFrame();
      loop.remove("plot");
      loop.glLost = false;
      vi.advanceTimersToNextFrame();
      expect(held.render).not.toHaveBeenCalled();
    });

    it("should draw again a key that drew where a removed key drew", () => {
      const { loop } = create();
      loop.set(request("hidden", ["lower2d"]));
      const below = request("below", ["lower2d"], MOVED);
      loop.set(below);
      const apart = request("apart", ["lower2d"], box.construct(200, 0, 10, 10));
      loop.set(apart);
      const otherCanvas = request("other", ["gl"]);
      loop.set(otherCanvas);
      vi.advanceTimersToNextFrame();
      loop.remove("hidden");
      vi.advanceTimersToNextFrame();
      expect(below.render).toHaveBeenCalledTimes(2);
      expect(apart.render).toHaveBeenCalledOnce();
      expect(otherCanvas.render).toHaveBeenCalledOnce();
    });

    it("should draw again the last full request of a key under a removal", () => {
      const { loop } = create();
      loop.set(request("hidden", ["upper2d", "lower2d"]));
      const full = request("plot", ["upper2d", "lower2d"]);
      loop.set(full);
      vi.advanceTimersToNextFrame();
      const tool = { ...request("plot", ["upper2d"]), priority: "low" as const };
      loop.set(tool);
      vi.advanceTimersToNextFrame();
      loop.remove("hidden");
      vi.advanceTimersToNextFrame();
      expect(full.render).toHaveBeenCalledTimes(2);
      expect(tool.render).toHaveBeenCalledOnce();
    });

    it("should keep the request that a key set after it drew under a removal", () => {
      const { loop, clear } = create();
      loop.set(request("hidden", ["lower2d"]));
      loop.set(request("plot", ["lower2d"], MOVED));
      vi.advanceTimersToNextFrame();
      clear.mockClear();
      const apart = box.construct(200, 0, 100, 100);
      const moved = request("plot", ["lower2d"], apart);
      loop.remove("hidden");
      loop.set(moved);
      vi.advanceTimersToNextFrame();
      expect(moved.render).toHaveBeenCalledOnce();
      expect(clear).toHaveBeenCalledWith(apart, ["lower2d"]);
    });

    it("should keep the held request of a key under a removal", () => {
      const { loop } = create();
      loop.set(request("hidden", ["gl"]));
      loop.set(request("plot", ["gl"], MOVED));
      vi.advanceTimersToNextFrame();
      loop.glLost = true;
      const held = request("plot", ["gl"], box.construct(200, 0, 100, 100));
      loop.set(held);
      vi.advanceTimersToNextFrame();
      loop.remove("hidden");
      vi.advanceTimersToNextFrame();
      loop.glLost = false;
      vi.advanceTimersToNextFrame();
      expect(held.render).toHaveBeenCalledOnce();
    });

    describe("on a switch between two tabs in one region", () => {
      const lastDraw = (req: ReturnType<typeof request>): number =>
        Math.max(...req.render.mock.invocationCallOrder);

      it("should keep the shown tab when the hidden tab leaves in the frame it draws", () => {
        const { loop, clear } = create();
        loop.set(request("hidden", ["lower2d", "gl"]));
        vi.advanceTimersToNextFrame();
        const shown = request("shown", ["lower2d", "gl"]);
        loop.remove("hidden");
        loop.set(shown);
        vi.advanceTimersToNextFrame();
        for (const c of ["lower2d", "gl"] as const)
          expect(lastDraw(shown)).toBeGreaterThan(
            Math.max(...clearsMeeting(clear, REGION, c)),
          );
      });

      it("should keep the shown tab when the hidden tab leaves in the next frame", () => {
        const { loop, clear } = create();
        loop.set(request("hidden", ["lower2d", "gl"]));
        vi.advanceTimersToNextFrame();
        const shown = request("shown", ["lower2d", "gl"]);
        loop.set(shown);
        vi.advanceTimersToNextFrame();
        loop.remove("hidden");
        vi.advanceTimersToNextFrame();
        expect(shown.render).toHaveBeenCalledTimes(2);
        for (const c of ["lower2d", "gl"] as const)
          expect(lastDraw(shown)).toBeGreaterThan(
            Math.max(...clearsMeeting(clear, REGION, c)),
          );
      });
    });
  });

  describe("render stats", () => {
    const createWithStats = (times: number[] = [], clear = vi.fn()) => {
      const stats = new render.Stats();
      let t = 0;
      const now = vi.fn(() => times.shift() ?? t++);
      const loop = new render.Loop({ handleError: vi.fn(), clear, stats, now });
      return { loop, stats, now };
    };

    it("should record nothing and read no clock while stats are off", () => {
      const { loop, stats, now } = createWithStats();
      loop.set({ ...request("plot", ["gl"]), reason: "data" });
      vi.advanceTimersToNextFrame();
      vi.advanceTimersToNextFrame();
      expect(now).not.toHaveBeenCalled();
      const report = stats.read();
      expect(report.frames).toEqual([]);
      expect(report.requests).toEqual({});
      expect(report.idleFrames).toBe(0);
    });

    it("should record each request of a frame with the times of the clock", () => {
      const { loop, stats } = createWithStats([10, 11, 13, 14, 17, 20]);
      stats.enabled = true;
      loop.set(request("plot", ["gl"]));
      loop.set(request("diagram", ["lower2d"]));
      vi.advanceTimersToNextFrame();
      const report = stats.read();
      expect(report.frames).toEqual([
        { start: 10, cpu: 10, requests: 2, reasons: [], gpuTimed: false, gpu: null },
      ]);
      expect(report.requests.plot).toMatchObject({ renders: 1, cpu: 2 });
      expect(report.requests.diagram).toMatchObject({ renders: 1, cpu: 3 });
    });

    it("should record the time of a request that throws", () => {
      const { loop, stats } = createWithStats([0, 1, 4, 5]);
      stats.enabled = true;
      loop.set({
        ...request("plot", ["gl"]),
        render: () => {
          throw new Error("boom");
        },
      });
      vi.advanceTimersToNextFrame();
      expect(stats.read().requests.plot).toMatchObject({ renders: 1, cpu: 3 });
    });

    it("should count a frame with no request as idle", () => {
      const { loop, stats } = createWithStats();
      stats.enabled = true;
      loop.wake();
      vi.advanceTimersToNextFrame();
      vi.advanceTimersToNextFrame();
      const report = stats.read();
      expect(report.idleFrames).toBe(1);
      expect(report.frames).toEqual([]);
    });

    it("should record the reasons of the requests that a frame drew", () => {
      const { loop, stats } = createWithStats();
      stats.enabled = true;
      loop.set({ ...request("plot", ["upper2d", "gl"]), reason: "data" });
      loop.set({ ...request("plot", ["upper2d"]), reason: "tool" });
      vi.advanceTimersToNextFrame();
      loop.set({ ...request("plot", ["upper2d"]), reason: "tool" });
      vi.advanceTimersToNextFrame();
      expect(stats.read().frames.map((f) => f.reasons)).toEqual([
        ["data", "tool"],
        ["tool"],
      ]);
    });

    it("should record the reason of a held request on the frame that draws it", () => {
      const { loop, stats } = createWithStats();
      stats.enabled = true;
      loop.glLost = true;
      loop.set({ ...request("plot", ["gl"]), reason: "data" });
      loop.set({ ...request("diagram", ["upper2d"]), reason: "tool" });
      vi.advanceTimersToNextFrame();
      loop.glLost = false;
      vi.advanceTimersToNextFrame();
      expect(stats.read().frames.map((f) => f.reasons)).toEqual([["tool"], ["data"]]);
    });

    it("should drop a reason noted before stats turn off", () => {
      const { loop, stats } = createWithStats();
      stats.enabled = true;
      loop.set({ ...request("plot", ["gl"]), reason: "data" });
      stats.enabled = false;
      vi.advanceTimersToNextFrame();
      stats.enabled = true;
      loop.set(request("plot", ["gl"]));
      vi.advanceTimersToNextFrame();
      expect(stats.read().frames.map((f) => f.reasons)).toEqual([[]]);
    });

    it("should count the draws of a request under its key", () => {
      const { loop, stats } = createWithStats();
      stats.enabled = true;
      loop.set({ ...request("plot", ["gl"]), render: () => stats.addDraw(30) });
      vi.advanceTimersToNextFrame();
      stats.addDraw(4);
      const report = stats.read();
      expect(report.requests.plot).toMatchObject({ draws: 1, vertices: 30 });
      expect(report.outside).toMatchObject({ draws: 1, vertices: 4 });
    });

    it("should flag the frame that the GPU timer times", () => {
      const { loop, stats } = createWithStats();
      const { gl, calls } = canvasTest.createGL({
        getExtension: () => ({ TIME_ELAPSED_EXT: 1, GPU_DISJOINT_EXT: 2 }),
        createQuery: () => ({}),
      });
      stats.gpu = render.GPUTimer.create(gl);
      stats.enabled = true;
      loop.set(request("plot", ["gl"]));
      vi.advanceTimersToNextFrame();
      loop.set(request("plot", ["gl"]));
      vi.advanceTimersToNextFrame();
      expect(stats.read().frames.map((f) => f.gpuTimed)).toEqual([true, false]);
      expect(calls.filter((c) => c.op === "beginQuery")).toHaveLength(1);
    });

    it("should end a timed frame when a clear throws", () => {
      const clear = vi.fn(() => {
        throw new Error("boom");
      });
      const { loop, stats } = createWithStats([], clear);
      const { gl, calls } = canvasTest.createGL({
        getExtension: () => ({ TIME_ELAPSED_EXT: 1, GPU_DISJOINT_EXT: 2 }),
        createQuery: () => ({}),
      });
      stats.gpu = render.GPUTimer.create(gl);
      stats.enabled = true;
      loop.set(request("plot", ["gl"]));
      vi.advanceTimersToNextFrame();
      expect(stats.read().frames.map((f) => f.gpuTimed)).toEqual([true]);
      expect(calls.filter((c) => c.op === "endQuery")).toHaveLength(1);
    });

    it("should record the GPU time of a timed frame once its result arrives", () => {
      const { loop, stats } = createWithStats();
      let available = false;
      const { gl } = canvasTest.createGL({
        getExtension: () => ({ TIME_ELAPSED_EXT: 1, GPU_DISJOINT_EXT: 2 }),
        createQuery: () => ({}),
        getQueryParameter: (_, p) =>
          p === canvasTest.GL_ENUMS.QUERY_RESULT_AVAILABLE ? available : 3e6,
      });
      stats.gpu = render.GPUTimer.create(gl);
      stats.enabled = true;
      loop.set(request("plot", ["gl"]));
      vi.advanceTimersToNextFrame();
      expect(stats.read().frames.map((f) => f.gpu)).toEqual([null]);
      available = true;
      expect(stats.read().frames.map((f) => f.gpu)).toEqual([3]);
    });

    it("should clear the stats on a read with reset", () => {
      const { loop, stats } = createWithStats();
      stats.enabled = true;
      loop.set(request("plot", ["gl"]));
      vi.advanceTimersToNextFrame();
      vi.advanceTimersToNextFrame();
      expect(stats.read(true).frames).toHaveLength(1);
      const report = stats.read();
      expect(report.frames).toEqual([]);
      expect(report.requests).toEqual({});
      expect(report.idleFrames).toBe(0);
    });

    it("should keep only the last 600 frames", () => {
      const { loop, stats } = createWithStats();
      stats.enabled = true;
      for (let i = 0; i < 601; i++) {
        loop.set(request("plot", ["gl"]));
        vi.advanceTimersToNextFrame();
      }
      const { frames, requests } = stats.read();
      expect(frames).toHaveLength(600);
      expect(requests.plot.renders).toBe(601);
    });
  });
});
