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

// noClip stands in for the clip of a render context, for specs that do not check it.
const noClip = (): (() => void) => () => {};

const REGION = box.construct(0, 0, 100, 100);
const MOVED = box.construct(50, 0, 100, 100);

const create = () => {
  const afterRender = vi.fn();
  const clear = vi.fn<(region: box.Box, canvases: render.CanvasVariant[]) => void>();
  const present = vi.fn<(drawn: Set<render.CanvasVariant>) => void>();
  const handleError = vi.fn();
  const loop = new render.Loop({
    clip: noClip,
    afterRender,
    clear,
    present,
    handleError,
  });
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
      loop = new render.Loop({
        clip: noClip,
        afterRender,
        clear: vi.fn(),
        handleError: vi.fn(),
      });
      loop.set(request("plot", ["gl"]));
      vi.advanceTimersToNextFrame();
      expect(diagram.render).not.toHaveBeenCalled();
      vi.advanceTimersToNextFrame();
      expect(diagram.render).toHaveBeenCalledOnce();
    });

    it("should draw a request that a render makes for its own key in the next frame", () => {
      const { loop } = create();
      const plot = request("plot", ["gl"]);
      plot.render.mockImplementationOnce(() => loop.set(plot));
      loop.set(plot);
      vi.advanceTimersToNextFrame();
      expect(plot.render).toHaveBeenCalledOnce();
      vi.advanceTimersToNextFrame();
      expect(plot.render).toHaveBeenCalledTimes(2);
      vi.advanceTimersToNextFrame();
      expect(plot.render).toHaveBeenCalledTimes(2);
      expect(vi.getTimerCount()).toBe(0);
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
      const loop = new render.Loop({
        clip: noClip,
        present,
        clear: vi.fn(),
        handleError: vi.fn(),
      });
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

  describe("priorityOf", () => {
    it("should let only new data wait for a later frame", () => {
      expect(render.priorityOf("data")).toBe("low");
      expect(render.priorityOf("layout")).toBe("high");
      expect(render.priorityOf("tool")).toBe("high");
    });
  });

  describe("budget", () => {
    const COST = 6;
    /** The frame interval of a 60 Hz display, in milliseconds. */
    const HZ_60 = 1000 / 60;
    /** The frame interval of a 120 Hz display, in milliseconds. */
    const HZ_120 = 1000 / 120;
    /** The frame interval of a 144 Hz display, in milliseconds. */
    const HZ_144 = 1000 / 144;
    const KEYS = Array.from({ length: 8 }, (_, i) => `a${i}`);
    /** A region of its own for each of KEYS, away from REGION. */
    const slot = (i: number): box.Box => box.construct(200 + i * 10, 200, 10, 10);

    /** The frames that the loop asked for and that have not come yet. */
    let pending: FrameRequestCallback[] = [];
    beforeEach(() => {
      pending = [];
      vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) =>
        pending.push(cb),
      );
    });
    afterEach(() => {
      vi.unstubAllGlobals();
    });

    interface TimedOptions {
      priority?: render.Priority;
      cost?: number;
      canvases?: render.CanvasVariant[];
      region?: box.Box;
    }

    /**
     * A loop on a clock that its frames and its renders move, as performance.now()
     * does for the timestamps of requestAnimationFrame.
     */
    const createClocked = () => {
      let t = 0;
      const draws: string[] = [];
      const clear =
        vi.fn<(region: box.Box, canvases: render.CanvasVariant[]) => void>();
      const present = vi.fn<(drawn: Set<render.CanvasVariant>) => void>();
      const loop = new render.Loop({
        clip: noClip,
        handleError: vi.fn(),
        clear,
        present,
        now: () => t,
      });
      /** A request whose render takes cost ms. */
      const timed = (
        key: string,
        {
          priority = "low",
          cost = COST,
          canvases = ["lower2d"],
          region = slot(KEYS.indexOf(key)),
        }: TimedOptions = {},
      ) => ({
        key,
        priority,
        canvases,
        region,
        render: vi.fn(() => {
          draws.push(key);
          t += cost;
        }),
      });
      /** Draws the frame at time. @returns the keys it drew, in order. */
      const frameAt = (time: number): string[] => {
        draws.length = 0;
        t = time;
        for (const cb of pending.splice(0)) cb(time);
        return [...draws];
      };
      return { loop, clear, present, timed, frameAt, now: () => t };
    };

    /**
     * A loop on a 60 Hz display that has seen two frames in a row, so its budget is
     * 12.5 ms, and two low requests of COST fill it.
     */
    const createTimed = () => {
      const clocked = createClocked();
      const { loop, timed, frameAt, now } = clocked;
      let time = 0;
      /** Draws the next frame of the display. @returns the keys it drew, in order. */
      const frame = (): string[] => {
        do time += HZ_60;
        while (time < now());
        return frameAt(time);
      };
      const warm = () => {
        for (const i of [0, 1])
          loop.set(timed(`warm${i}`, { cost: 7, region: slot(20 + i) }));
      };
      warm();
      frame();
      warm();
      frame();
      frame();
      clocked.clear.mockClear();
      clocked.present.mockClear();
      /** Draws a low request of each of KEYS once, so the loop knows their costs. */
      const setKeys = (): void => {
        for (const k of KEYS) loop.set(timed(k));
      };
      return { ...clocked, frame, setKeys };
    };

    it("should draw low requests oldest first until the budget, and the rest in later frames", () => {
      const { loop, timed, frame, setKeys } = createTimed();
      setKeys();
      expect(frame()).toEqual(KEYS);
      setKeys();
      expect(frame()).toEqual(["a0", "a1"]);
      loop.set(timed("a0"));
      expect(frame()).toEqual(["a2", "a3"]);
      expect(frame()).toEqual(["a4", "a5"]);
      expect(frame()).toEqual(["a6", "a7"]);
      expect(frame()).toEqual(["a0"]);
      expect(pending).toEqual([]);
    });

    it("should leave a low request whose cost would take the frame past the budget", () => {
      const { loop, timed, frame } = createTimed();
      const set = () => {
        for (const k of ["a0", "a1"]) loop.set(timed(k, { cost: 7 }));
      };
      set();
      frame();
      set();
      expect(frame()).toEqual(["a0"]);
      expect(frame()).toEqual(["a1"]);
    });

    it("should cost a request by the last render of its key on the same canvases", () => {
      const { loop, timed, frame } = createTimed();
      const ALL: render.CanvasVariant[] = ["gl", "lower2d", "upper2d"];
      const data = () => timed("plot", { cost: 7, canvases: ALL, region: REGION });
      loop.set(data());
      loop.set(timed("a0"));
      frame();
      loop.set(timed("plot", { priority: "high", cost: 1, canvases: ["upper2d"] }));
      expect(frame()).toEqual(["plot"]);
      loop.set(data());
      loop.set(timed("a0"));
      expect(frame()).toEqual(["plot"]);
      expect(frame()).toEqual(["a0"]);
    });

    it("should draw every high request past the budget", () => {
      const { loop, timed, frame } = createTimed();
      const setHigh = () => {
        for (const k of KEYS) loop.set(timed(k, { priority: "high" }));
      };
      setHigh();
      frame();
      setHigh();
      expect(frame()).toEqual(KEYS);
    });

    it("should draw a high request set after waiting low requests in the next frame", () => {
      const { loop, timed, frame, setKeys } = createTimed();
      const hover = () => timed("hover", { priority: "high", region: REGION });
      setKeys();
      loop.set(hover());
      frame();
      setKeys();
      loop.set(hover());
      expect(frame()).toEqual(["hover", "a0"]);
    });

    it("should draw one low request in a frame that its high requests fill", () => {
      const { loop, timed, frame } = createTimed();
      const set = () => {
        loop.set(timed("plot", { priority: "high", cost: 13, region: REGION }));
        loop.set(timed("a0"));
        loop.set(timed("a1"));
      };
      set();
      frame();
      set();
      expect(frame()).toEqual(["plot", "a0"]);
      expect(frame()).toEqual(["a1"]);
    });

    it("should keep the place of a request replaced while it waits", () => {
      const { loop, timed, frame, setKeys } = createTimed();
      setKeys();
      frame();
      setKeys();
      expect(frame()).toEqual(["a0", "a1"]);
      const replaced = timed("a3");
      loop.set(replaced);
      expect(frame()).toEqual(["a2", "a3"]);
      expect(replaced.render).toHaveBeenCalledTimes(1);
    });

    it("should keep what a waiting request drew until the frame that draws it", () => {
      const { loop, clear, timed, frame, setKeys } = createTimed();
      setKeys();
      frame();
      setKeys();
      clear.mockClear();
      expect(frame()).toEqual(["a0", "a1"]);
      expect(clearsMeeting(clear, slot(0), "lower2d")).toHaveLength(1);
      expect(clearsMeeting(clear, slot(2), "lower2d")).toEqual([]);
      const moved = timed("a2", { region: slot(9) });
      loop.set(moved);
      clear.mockClear();
      expect(frame()).toEqual(["a2", "a3"]);
      const drawn = moved.render.mock.invocationCallOrder[0];
      for (const b of [slot(2), slot(9)]) {
        const clears = clearsMeeting(clear, b, "lower2d");
        expect(clears).toHaveLength(1);
        expect(clears[0]).toBeLessThan(drawn);
      }
    });

    it.each([
      ["tool", "data"],
      ["data", "tool"],
    ] as const)(
      "should keep the request with more canvases at the higher priority when %s comes before %s",
      (...order) => {
        const { loop, timed, frame, setKeys } = createTimed();
        const ALL: render.CanvasVariant[] = ["gl", "lower2d", "upper2d"];
        setKeys();
        loop.set(timed("plot", { canvases: ALL, region: REGION }));
        frame();
        setKeys();
        const requests = {
          tool: timed("plot", { priority: "high", canvases: ["upper2d"] }),
          data: timed("plot", { canvases: ALL, region: REGION }),
        };
        for (const r of order) loop.set(requests[r]);
        expect(frame()).toEqual(["plot", "a0"]);
        expect(requests.data.render).toHaveBeenCalledOnce();
        expect(requests.tool.render).not.toHaveBeenCalled();
      },
    );

    it("should draw a request held while the GL context was lost before newer requests", () => {
      const { loop, timed, frame } = createTimed();
      const held = () => timed("a0", { canvases: ["gl"] });
      const setNewer = () => {
        for (const k of ["a1", "a2"]) loop.set(timed(k));
      };
      loop.set(held());
      setNewer();
      frame();
      loop.glLost = true;
      loop.set(held());
      expect(frame()).toEqual([]);
      setNewer();
      loop.glLost = false;
      expect(frame()).toEqual(["a0", "a1"]);
      expect(frame()).toEqual(["a2"]);
    });

    it("should draw again a key under a removal in the frame of the removal", () => {
      const { loop, timed, frame, setKeys } = createTimed();
      setKeys();
      loop.set(timed("under", { region: REGION }));
      loop.set(timed("gone", { priority: "high", region: REGION }));
      frame();
      setKeys();
      loop.remove("gone");
      expect(frame()).toEqual(["under", "a0"]);
    });

    describe("the old box of a moved request", () => {
      const AWAY = box.construct(300, 300, 10, 10);

      it("should draw a key under it in the frame of the move, past the budget", () => {
        const { loop, timed, frame, setKeys } = createTimed();
        setKeys();
        const under = timed("under", { region: MOVED });
        loop.set(under);
        loop.set(timed("mover", { priority: "high", region: REGION }));
        frame();
        setKeys();
        loop.set(timed("mover", { priority: "high", region: AWAY }));
        expect(frame()).toEqual(["mover", "a0", "under"]);
        expect(under.render).toHaveBeenCalledTimes(2);
      });

      it("should draw the keys under a key that joins the frame and moved too", () => {
        const { loop, timed, frame, setKeys } = createTimed();
        setKeys();
        loop.set(timed("under", { region: MOVED }));
        loop.set(timed("deeper", { region: box.construct(120, 0, 100, 100) }));
        loop.set(timed("mover", { priority: "high", region: REGION }));
        frame();
        setKeys();
        const waiting = timed("under", { region: box.construct(400, 400, 10, 10) });
        loop.set(waiting);
        loop.set(timed("mover", { priority: "high", region: AWAY }));
        expect(frame()).toEqual(["mover", "a0", "under", "deeper"]);
        expect(waiting.render).toHaveBeenCalledOnce();
      });

      it("should draw no key under a waiting request until the frame that draws it", () => {
        const { loop, timed, frame, setKeys } = createTimed();
        setKeys();
        loop.set(timed("under", { region: MOVED }));
        loop.set(timed("mover", { region: REGION }));
        frame();
        setKeys();
        loop.set(timed("mover", { region: AWAY }));
        expect(frame()).toEqual(["a0", "a1"]);
        expect(frame()).toEqual(["a2", "a3"]);
        expect(frame()).toEqual(["a4", "a5"]);
        expect(frame()).toEqual(["a6", "a7"]);
        expect(frame()).toEqual(["mover", "under"]);
      });

      it("should hold a key under it that draws on the GL canvas while GL is lost", () => {
        const { loop, timed, frame } = createTimed();
        const mover = (region: box.Box) =>
          timed("mover", { priority: "high", canvases: ["upper2d"], region });
        const plot = timed("plot", { canvases: ["gl", "upper2d"], region: MOVED });
        loop.set(plot);
        loop.set(mover(REGION));
        frame();
        loop.glLost = true;
        loop.set(mover(AWAY));
        expect(frame()).toEqual(["mover"]);
        loop.glLost = false;
        expect(frame()).toEqual(["plot"]);
      });
    });

    it("should present only the canvases of the requests that it drew", () => {
      const { loop, present, timed, frame } = createTimed();
      const set = () => {
        loop.set(timed("plot", { cost: 10, canvases: ["gl"], region: REGION }));
        loop.set(timed("log", { cost: 10, canvases: ["upper2d"], region: REGION }));
      };
      set();
      frame();
      set();
      present.mockClear();
      expect(frame()).toEqual(["plot"]);
      expect(present).toHaveBeenCalledExactlyOnceWith(new Set(["gl"]));
    });

    describe("from the interval between frames", () => {
      const MANY = Array.from({ length: 20 }, (_, i) => `b${i}`);

      /** A loop that knows the costs of MANY, each 1 ms to draw. */
      const createMany = () => {
        const clocked = createClocked();
        const { loop, timed, frameAt, now } = clocked;
        const many = (k: string) =>
          timed(k, { cost: 1, region: slot(30 + MANY.indexOf(k)) });
        /** Sets a low request of each of MANY. */
        const setMany = () => {
          for (const k of MANY) loop.set(many(k));
        };
        setMany();
        frameAt(0);
        /** Draws a frame at each of times. @returns how many keys each drew. */
        const counts = (...times: number[]) => times.map((t) => frameAt(t).length);
        /**
         * Draws frames for duration ms from time from, as a display with the given
         * refresh interval shows them: each frame comes at the first refresh after the
         * last one ended, and each key of MANY asks again before each frame. each, when
         * given, runs before each frame too.
         * @returns how many keys of MANY each frame drew, the time of each frame, and
         * the time of the next frame.
         */
        const show = (
          refresh: number,
          from: number,
          duration: number,
          each?: () => void,
        ) => {
          const drawn: number[] = [];
          const times: number[] = [];
          let time = from;
          while (time < from + duration) {
            setMany();
            each?.();
            times.push(time);
            drawn.push(frameAt(time).filter((k) => MANY.includes(k)).length);
            time = from + (Math.floor((now() - from) / refresh) + 1) * refresh;
          }
          return { drawn, times, next: time };
        };
        return { ...clocked, many, setMany, counts, show };
      };

      it("should take three quarters of the frame of a 60 Hz display", () => {
        const { setMany, counts } = createMany();
        setMany();
        expect(counts(100, 100 + HZ_60, 100 + 2 * HZ_60)).toEqual([6, 12, 2]);
      });

      it("should keep the budget of a 120 Hz display within its frame", () => {
        const { setMany, counts } = createMany();
        setMany();
        const times = [0, 1, 2, 3].map((i) => 100 + i * HZ_120);
        expect(counts(...times)).toEqual([6, 6, 6, 2]);
      });

      it("should take the budget of a 120 Hz display after a first gap of 60 Hz on it", () => {
        const { setMany, counts, show } = createMany();
        setMany();
        expect(counts(100, 100 + HZ_60)).toEqual([6, 12]);
        const { drawn, times } = show(HZ_120, 100 + 4 * HZ_120, 1500);
        expect(drawn[0]).toBe(12);
        expect(drawn.slice(-5)).toEqual([6, 6, 6, 6, 6]);
        expect(times.at(-1)! - times.at(-2)!).toBeCloseTo(HZ_120);
      });

      it("should take the budget of a 120 Hz display when the window moves to one from a 60 Hz display", () => {
        const { show } = createMany();
        const sixty = show(HZ_60, 100, 2000);
        expect(sixty.drawn.slice(1).filter((n) => n === 6)).toHaveLength(1);
        expect(sixty.drawn.slice(-3)).toEqual([12, 12, 12]);
        const { drawn, times } = show(HZ_120, 2100, 1500);
        expect(drawn[0]).toBe(12);
        expect(drawn.slice(-5)).toEqual([6, 6, 6, 6, 6]);
        expect(times.at(-1)! - times.at(-2)!).toBeCloseTo(HZ_120);
      });

      it("should take the budget of a 60 Hz display again when the window moves back to one from a 120 Hz display", () => {
        const { show } = createMany();
        show(HZ_60, 100, 2000);
        const fast = show(HZ_120, 2100, 1500);
        expect(fast.drawn.slice(-5)).toEqual([6, 6, 6, 6, 6]);
        const { drawn } = show(HZ_60, fast.next, 2000);
        expect(drawn.slice(0, 5)).toEqual([6, 6, 6, 6, 6]);
        expect(drawn.slice(-5)).toEqual([12, 12, 12, 12, 12]);
      });

      it("should not raise the budget of a 120 Hz display on the gaps that its own long frames make", () => {
        const { loop, timed, show } = createMany();
        show(HZ_60, 100, 2000);
        const fast = show(HZ_120, 2100, 1500);
        const slow = () =>
          loop.set(timed("slow", { priority: "high", cost: 9, region: slot(60) }));
        const late = show(HZ_120, fast.next, 2500, slow);
        expect(late.times.at(-1)! - late.times.at(-2)!).toBeCloseTo(2 * HZ_120);
        const { drawn } = show(HZ_120, late.next, 100);
        expect(drawn).toEqual(drawn.map(() => 6));
      });

      it("should not raise the budget of a 120 Hz display after a long pause", () => {
        const { loop, timed, show } = createMany();
        show(HZ_60, 100, 2000);
        const fast = show(HZ_120, 2100, 1500);
        const slow = () =>
          loop.set(timed("slow", { priority: "high", cost: 9, region: slot(60) }));
        const late = show(HZ_120, fast.next, 1500, slow);
        const { drawn } = show(HZ_120, late.next + 500, 1500, slow);
        expect(drawn).toEqual(drawn.map(() => 1));
      });

      it("should take three quarters of the frame of a display faster than 120 Hz", () => {
        const { loop, timed, many, setMany, counts } = createMany();
        const big = () => timed("big", { cost: 6, region: slot(60) });
        loop.set(big());
        counts(50);
        loop.set(many("b0"));
        loop.set(big());
        expect(counts(100)).toEqual([1]);
        setMany();
        expect(counts(100 + HZ_144, 100 + 2 * HZ_144)).toEqual([1, 5]);
      });

      it("should not raise the budget of a display faster than 120 Hz to probe", () => {
        const { loop, timed, many, setMany, counts, show } = createMany();
        const big = () => timed("big", { cost: 6, region: slot(60) });
        loop.set(big());
        counts(50);
        loop.set(many("b0"));
        loop.set(big());
        counts(100);
        setMany();
        expect(counts(100 + HZ_144, 100 + 2 * HZ_144)).toEqual([1, 5]);
        const { drawn } = show(HZ_144, 100 + 3 * HZ_144, 1500);
        expect(Math.max(...drawn)).toBe(5);
      });

      it("should keep the budget of a display faster than 120 Hz within its frame after a frame that missed one", () => {
        const { loop, timed, setMany, counts } = createMany();
        setMany();
        loop.set(timed("hover", { priority: "high", cost: 2, region: slot(60) }));
        expect(counts(100, 100 + 2 * HZ_144)).toEqual([7, 6]);
      });

      it("should keep the budget of a 60 Hz display on a host that paces frames slower", () => {
        const { setMany, counts } = createMany();
        setMany();
        expect(counts(100, 150, 200)).toEqual([6, 12, 2]);
      });

      it("should not grow the budget under a sequence of frames that end late", () => {
        const { loop, timed, setMany, counts } = createMany();
        const slow = () =>
          timed("slow", { priority: "high", cost: 20, region: slot(60) });
        loop.set(slow());
        counts(50);
        setMany();
        for (let i = 0; i < 3; i++) {
          loop.set(slow());
          expect(counts(100 + i * 2 * HZ_60)).toEqual([2]);
        }
        expect(counts(100 + 6 * HZ_60)).toEqual([6]);
      });

      it("should learn nothing from the time after a frame that asked for no next one", () => {
        const { loop, many, setMany, counts } = createMany();
        loop.set(many("b0"));
        expect(counts(100)).toEqual([1]);
        setMany();
        expect(counts(100 + 2 * HZ_60)).toEqual([6]);
      });
    });
  });

  describe("render stats", () => {
    const createWithStats = (times: number[] = [], clear = vi.fn()) => {
      const stats = new render.Stats();
      let t = 0;
      const now = vi.fn(() => times.shift() ?? t++);
      const loop = new render.Loop({
        clip: noClip,
        handleError: vi.fn(),
        clear,
        stats,
        now,
      });
      return { loop, stats, now };
    };

    it("should record nothing while stats are off", () => {
      const { loop, stats } = createWithStats();
      loop.set({ ...request("plot", ["gl"]), reason: "data" });
      vi.advanceTimersToNextFrame();
      vi.advanceTimersToNextFrame();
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
        {
          start: 10,
          cpu: 10,
          requests: 2,
          deferred: 0,
          reasons: [],
          gpuTimed: false,
          gpu: null,
        },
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

    it("should record the requests that a frame left for a later frame", () => {
      const stats = new render.Stats();
      let t = 0;
      const loop = new render.Loop({
        clip: noClip,
        handleError: vi.fn(),
        clear: vi.fn(),
        stats,
        now: () => (t += 7),
      });
      stats.enabled = true;
      const set = () => {
        for (const k of ["a", "b"])
          loop.set({ ...request(k, ["gl"]), priority: "low" as const });
      };
      set();
      vi.advanceTimersToNextFrame();
      set();
      vi.advanceTimersToNextFrame();
      vi.advanceTimersToNextFrame();
      expect(stats.read().frames.map((f) => [f.requests, f.deferred])).toEqual([
        [2, 0],
        [1, 1],
        [1, 0],
      ]);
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

  describe("damage", () => {
    const DAMAGE = box.construct(10, 10, 20, 20);

    const setup = () => {
      const clear =
        vi.fn<(region: box.Box, canvases: render.CanvasVariant[]) => void>();
      const clip = vi.fn<
        (boxes: box.Box[], canvases: render.CanvasVariant[]) => () => void
      >(() => () => {});
      const handleError = vi.fn();
      const loop = new render.Loop({ clear, clip, handleError });
      return { loop, clear, clip, handleError };
    };

    // damaged returns a request whose damage is boxes, drawn once so that its next
    // frame takes its damage.
    const damaged = (
      loop: render.Loop,
      boxes: () => box.Box[],
      region: box.Box = REGION,
      overscan?: xy.XY,
    ) => {
      const req = { ...request("diagram", ["upper2d"], region), overscan };
      loop.set({ ...req, damage: boxes });
      vi.advanceTimersToNextFrame();
      req.render.mockClear();
      return req;
    };

    it("should clear and draw the whole region the first time a key draws", () => {
      const { loop, clear } = setup();
      const req = request("diagram", ["upper2d"]);
      loop.set({ ...req, damage: () => [DAMAGE] });
      vi.advanceTimersToNextFrame();
      expect(clear.mock.calls).toEqual([[REGION, ["upper2d"]]]);
      expect(req.render).toHaveBeenCalledWith([REGION]);
    });

    it("should draw a request with no damage even when its region has no area", () => {
      const { loop, clip } = setup();
      const empty = box.construct(10, 10, 0, 0);
      const req = request("plot", ["gl"], empty);
      loop.set(req);
      vi.advanceTimersToNextFrame();
      expect(req.render).toHaveBeenCalledWith([empty]);
      expect(clip).toHaveBeenCalledWith([empty], ["gl"]);
    });

    it("should take the damage even when it draws the whole region", () => {
      const { loop } = setup();
      const damage = vi.fn(() => [DAMAGE]);
      loop.set({ ...request("diagram", ["upper2d"]), damage });
      vi.advanceTimersToNextFrame();
      expect(damage).toHaveBeenCalledOnce();
    });

    it("should clear and draw only the damage once the key has drawn", () => {
      const { loop, clear, clip } = setup();
      const req = damaged(loop, () => [DAMAGE]);
      clear.mockClear();
      loop.set({ ...req, damage: () => [DAMAGE] });
      vi.advanceTimersToNextFrame();
      expect(clear.mock.calls).toEqual([[DAMAGE, ["upper2d"]]]);
      expect(clip).toHaveBeenLastCalledWith([DAMAGE], ["upper2d"]);
      expect(req.render).toHaveBeenCalledWith([DAMAGE]);
    });

    it("should read the damage in the frame that draws the request", () => {
      const { loop } = setup();
      let boxes = [box.construct(0, 0, 5, 5)];
      const req = damaged(loop, () => boxes);
      loop.set({ ...req, damage: () => boxes });
      boxes = [DAMAGE];
      vi.advanceTimersToNextFrame();
      expect(req.render).toHaveBeenCalledWith([DAMAGE]);
    });

    it("should clear the damage in the overscan, and draw it only in the region", () => {
      const { loop, clear } = setup();
      const overscan = xy.construct(5);
      const corner = box.construct(90, 90, 30, 30);
      const req = damaged(loop, () => [corner], REGION, overscan);
      clear.mockClear();
      loop.set({ ...req, overscan, damage: () => [corner] });
      vi.advanceTimersToNextFrame();
      expect(clear.mock.calls).toEqual([[box.construct(90, 90, 15, 15), ["upper2d"]]]);
      expect(req.render).toHaveBeenCalledWith([box.construct(90, 90, 10, 10)]);
    });

    it.each<[string, box.Box[]]>([
      ["no boxes", []],
      ["boxes outside the region", [box.construct(200, 200, 10, 10)]],
    ])("should clear and draw nothing for %s", (_, boxes) => {
      const { loop, clear, clip } = setup();
      const req = damaged(loop, () => boxes);
      clear.mockClear();
      clip.mockClear();
      loop.set({ ...req, damage: () => boxes });
      vi.advanceTimersToNextFrame();
      expect(clear).not.toHaveBeenCalled();
      expect(clip).not.toHaveBeenCalled();
      expect(req.render).not.toHaveBeenCalled();
    });

    it("should clear and draw the whole region when the key moved", () => {
      const { loop } = setup();
      const req = damaged(loop, () => [DAMAGE]);
      loop.set({ ...req, region: MOVED, damage: () => [DAMAGE] });
      vi.advanceTimersToNextFrame();
      expect(req.render).toHaveBeenCalledWith([MOVED]);
    });

    it("should draw the whole region of a key that a removed key drew over", () => {
      const { loop } = setup();
      loop.set(request("hidden", ["upper2d"], DAMAGE));
      const req = damaged(loop, () => []);
      loop.remove("hidden");
      vi.advanceTimersToNextFrame();
      expect(req.render).toHaveBeenCalledWith([REGION]);
    });

    it("should draw the whole region and report the error when the damage throws", () => {
      const { loop, handleError } = setup();
      const req = damaged(loop, () => [DAMAGE]);
      const err = new Error("no damage");
      loop.set({
        ...req,
        damage: () => {
          throw err;
        },
      });
      vi.advanceTimersToNextFrame();
      expect(req.render).toHaveBeenCalledWith([REGION]);
      expect(handleError).toHaveBeenCalledWith(
        err,
        "Failed to find the damage of a render",
      );
    });

    it("should clip each render to its damage, and remove the clip after it throws", () => {
      const { loop, clip, handleError } = setup();
      const req = damaged(loop, () => [DAMAGE]);
      const order: string[] = [];
      clip.mockImplementation(() => {
        order.push("clip");
        return () => order.push("unclip");
      });
      req.render.mockImplementation(() => {
        order.push("render");
        throw new Error("render failed");
      });
      loop.set({ ...req, damage: () => [DAMAGE] });
      vi.advanceTimersToNextFrame();
      expect(order).toEqual(["clip", "render", "unclip"]);
      expect(handleError).toHaveBeenCalledWith(expect.any(Error), "Failed to render");
    });
  });
});
