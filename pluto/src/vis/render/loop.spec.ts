// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const create = () => {
  const afterRender = vi.fn();
  const loop = new render.Loop({ afterRender, handleError: vi.fn() });
  return { loop, afterRender };
};

const request = (
  key: string,
  canvases: render.CanvasVariant[],
  cleanup?: render.Cleanup,
): render.Request & { render: ReturnType<typeof vi.fn> } => ({
  key,
  priority: "high",
  canvases,
  render: vi.fn(() => cleanup),
});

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
      loop = new render.Loop({ afterRender, handleError: vi.fn() });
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
      const loop = new render.Loop({ present, handleError: vi.fn() });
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

    it("should hold back the cleanup of a held request", () => {
      const { loop } = create();
      const cleanup = vi.fn();
      loop.set(request("plot", ["gl"], cleanup));
      vi.advanceTimersToNextFrame();
      loop.glLost = true;
      loop.set(request("plot", ["gl"]));
      vi.advanceTimersToNextFrame();
      expect(cleanup).not.toHaveBeenCalled();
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

    it("should clean each canvas with the cleanup of the render that drew on it", () => {
      const { loop } = create();
      const first = vi.fn<render.Cleanup>();
      loop.set(request("plot", ["upper2d", "lower2d", "gl"], first));
      vi.advanceTimersToNextFrame();
      loop.glLost = true;
      const held = request("plot", ["upper2d", "lower2d", "gl"]);
      loop.set(held);
      vi.advanceTimersToNextFrame();
      const tool = vi.fn<render.Cleanup>();
      loop.set({ ...request("plot", ["upper2d"], tool), priority: "low" });
      vi.advanceTimersToNextFrame();
      loop.glLost = false;
      vi.advanceTimersToNextFrame();
      expect(first.mock.calls.map(([req]) => req.canvases)).toEqual([
        ["upper2d"],
        ["lower2d", "gl"],
      ]);
      expect(tool).toHaveBeenCalledExactlyOnceWith({ ...held, canvases: ["upper2d"] });
    });

    it("should run the cleanup and the render of each held request", () => {
      const { loop, afterRender } = create();
      const cleanup = vi.fn();
      loop.set(request("plot", ["gl"], cleanup));
      vi.advanceTimersToNextFrame();
      loop.glLost = true;
      const held = request("plot", ["gl"]);
      loop.set(held);
      vi.advanceTimersToNextFrame();
      expect(held.render).not.toHaveBeenCalled();
      loop.glLost = false;
      vi.advanceTimersToNextFrame();
      expect(cleanup).toHaveBeenCalledExactlyOnceWith(held);
      expect(held.render).toHaveBeenCalledOnce();
      expect(afterRender).toHaveBeenCalledTimes(2);
    });
  });

  describe("when a cleanup throws", () => {
    const throwing = (): render.Request & { render: ReturnType<typeof vi.fn> } =>
      request("plot", ["gl"], () => {
        throw new Error("boom");
      });

    it("should report the error once and stop asking for frames", () => {
      const handleError = vi.fn();
      const loop = new render.Loop({ handleError });
      loop.set(throwing());
      vi.advanceTimersToNextFrame();
      loop.set(request("plot", ["gl"]));
      for (let i = 0; i < 5; i++) vi.advanceTimersToNextFrame();
      expect(handleError).toHaveBeenCalledOnce();
      expect(vi.getTimerCount()).toBe(0);
    });

    it("should still draw the request and the other requests of the frame", () => {
      const { loop } = create();
      loop.set(throwing());
      vi.advanceTimersToNextFrame();
      const plot = request("plot", ["gl"]);
      const diagram = request("diagram", ["lower2d"]);
      loop.set(plot);
      loop.set(diagram);
      vi.advanceTimersToNextFrame();
      expect(plot.render).toHaveBeenCalledOnce();
      expect(diagram.render).toHaveBeenCalledOnce();
    });
  });

  describe("render stats", () => {
    const createWithStats = (times: number[] = []) => {
      const stats = new render.Stats();
      let t = 0;
      const now = vi.fn(() => times.shift() ?? t++);
      const loop = new render.Loop({ handleError: vi.fn(), stats, now });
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

    it("should end a timed frame when a cleanup throws", () => {
      const { loop, stats } = createWithStats();
      const { gl, calls } = canvasTest.createGL({
        getExtension: () => ({ TIME_ELAPSED_EXT: 1, GPU_DISJOINT_EXT: 2 }),
        createQuery: () => ({}),
      });
      loop.set(
        request("plot", ["gl"], () => {
          throw new Error("boom");
        }),
      );
      vi.advanceTimersToNextFrame();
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
