// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type runtime, scale, Series, xy } from "@synnaxlabs/x";
import { afterEach, assert, beforeEach, describe, expect, it, vi } from "vitest";

import { aetherTest } from "@/aether/testutil";
import { buildStack, mountCanvas } from "@/testutil/internal";
import { canvas } from "@/vis/canvas/aether";
import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const { GL_ENUMS } = canvasTest;

const mount = (
  os: runtime.OS = "macOS",
  returns?: Record<string, (...args: unknown[]) => unknown>,
) => {
  const m = mountCanvas({
    os,
    returns,
    registry: { [aetherTest.Leaf.TYPE]: aetherTest.Leaf },
  });
  const { renderCtx } = m.canvas;
  assert(renderCtx instanceof render.GLContext);
  const count = (op: string) => m.calls.filter((c) => c.op === op).length;
  const lose = (): Event => {
    const event = new Event("webglcontextlost", { cancelable: true });
    m.glCanvas.dispatchEvent(event);
    return event;
  };
  const restore = () => m.glCanvas.dispatchEvent(new Event("webglcontextrestored"));
  const statuses = () => m.stack.providers.status?.state.statuses ?? [];
  return { ...m, renderCtx, statuses, count, lose, restore };
};

const teardowns: (() => void)[] = [];

const openBitmap = (webgl: boolean) => {
  const { gl, calls } = canvasTest.createGL();
  const recorder = canvasTest.record();
  const surfaces2D = [
    recorder.lower2d.raw,
    recorder.upper2d.raw,
    recorder.overlay2d.raw,
  ];
  const ports = canvasTest.stubHandoff(webgl ? [gl, ...surfaces2D] : surfaces2D);
  const { port1, port2 } = new MessageChannel();
  const frames: render.Frame[] = [];
  let acking = true;
  const ack = () => port1.postMessage(null);
  port1.onmessage = ({ data }: MessageEvent<render.Frame>) => {
    frames.push(data);
    if (acking) ack();
  };
  const stall = () => {
    acking = false;
  };
  const stack = buildStack({ registry: canvas.REGISTRY });
  teardowns.push(() => stack.driver.delete([aetherTest.ROOT_KEY]));
  const path = [...stack.basePath, "canvas"];
  stack.driver.update(path, canvas.Canvas.TYPE, {
    bootstrap: true,
    webgl,
    framePort: port2,
    region: box.construct(0, 0, 100, 100),
    dpr: 1,
    os: "macOS",
  });
  const { renderCtx } = stack.driver.find<canvas.Canvas>(path);
  assert(renderCtx != null);
  const posted = () => {
    vi.advanceTimersToNextFrame();
    return frames.map((f) => Object.keys(f).sort());
  };
  const remove = () => stack.driver.delete(path);
  return { renderCtx, calls, ports, posted, stall, ack, remove, frames };
};

const mountBitmap = () => {
  const { renderCtx, ...rest } = openBitmap(true);
  assert(renderCtx instanceof render.GLContext);
  const { glCanvas } = renderCtx;
  const lose = () => glCanvas.dispatchEvent(new Event("webglcontextlost"));
  const restore = () => glCanvas.dispatchEvent(new Event("webglcontextrestored"));
  return { ...rest, renderCtx, lose, restore };
};

const ALL = ["gl", "lower2d", "overlay2d", "upper2d"];

const glRequest = (): render.Request => ({
  key: "plot",
  priority: "high",
  canvases: ["gl"],
  region: box.construct(0, 0, 10, 10),
  render: vi.fn(),
});

describe("render.Context", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["requestAnimationFrame"] });
  });

  afterEach(() => {
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  describe("when the canvas gives no WebGL context", () => {
    it("should bootstrap the canvas without a render context", () => {
      const { canvas: c } = mountCanvas({ gpuMissing: true });
      expect(c.state).toMatchObject({ bootstrapped: true, gpuMissing: true });
      expect(c.renderCtx).toBeNull();
    });

    it("should still update its children", () => {
      const { stack, path } = mountCanvas({
        gpuMissing: true,
        registry: { [aetherTest.Leaf.TYPE]: aetherTest.Leaf },
      });
      const child = [...path, "child"];
      stack.driver.update(child, aetherTest.Leaf.TYPE, { value: 1 });
      expect(stack.driver.find<aetherTest.Leaf>(child).state).toEqual({ value: 1 });
    });
  });

  describe("when it hands frames off as bitmaps", () => {
    it("should post a bitmap of every canvas on the first frame", () => {
      const { frames, posted } = mountBitmap();
      expect(posted()).toEqual([ALL]);
      expect(frames[0].gl).toEqual({ width: 100, height: 100 });
    });

    it("should post nothing when nothing changed", () => {
      const { posted } = mountBitmap();
      posted();
      expect(posted()).toHaveLength(1);
    });

    it("should post only the canvases that a render drew on", () => {
      const { renderCtx, posted } = mountBitmap();
      posted();
      renderCtx.loop.set({ ...glRequest(), canvases: ["upper2d"] });
      expect(posted().at(-1)).toEqual(["upper2d"]);
    });

    it("should post no frame until the page acknowledges the last one", () => {
      const { renderCtx, posted, stall } = mountBitmap();
      stall();
      posted();
      renderCtx.loop.set({ ...glRequest(), canvases: ["upper2d"] });
      expect(posted()).toHaveLength(1);
    });

    it("should post the canvases that changed while waiting after the ack", () => {
      const { renderCtx, posted, stall, ack } = mountBitmap();
      stall();
      posted();
      renderCtx.loop.set({ ...glRequest(), canvases: ["upper2d"] });
      posted();
      ack();
      expect(posted()).toEqual([ALL, ["upper2d"]]);
    });

    it("should post one frame for every change made during a stall", () => {
      const { renderCtx, posted, stall, ack } = mountBitmap();
      renderCtx.loop.set({ ...glRequest(), key: "diagram", canvases: ["lower2d"] });
      stall();
      posted();
      renderCtx.loop.set({ ...glRequest(), canvases: ["upper2d"] });
      posted();
      renderCtx.loop.remove("diagram");
      posted();
      ack();
      posted();
      expect(posted()).toEqual([ALL, ["lower2d", "upper2d"]]);
    });

    it("should close the frame port when the canvas is deleted", () => {
      const { ports, posted, remove } = mountBitmap();
      posted();
      remove();
      expect(ports.map((p) => p.closed)).toEqual([true]);
    });

    it("should post the canvases that a removal cleared", () => {
      const { renderCtx, posted } = mountBitmap();
      renderCtx.loop.set({ ...glRequest(), key: "diagram", canvases: ["lower2d"] });
      posted();
      renderCtx.loop.remove("diagram");
      expect(posted().at(-1)).toEqual(["lower2d"]);
    });

    it("should post every canvas at the new size after a resize", () => {
      const { renderCtx, frames, posted } = mountBitmap();
      posted();
      renderCtx.resize(box.construct(0, 0, 200, 100), 1);
      expect(posted().at(-1)).toEqual(ALL);
      expect(frames.at(-1)?.lower2d).toEqual({ width: 200, height: 100 });
    });

    it("should resolve the back buffer into the GL canvas before posting it", () => {
      const { calls, posted } = mountBitmap();
      posted();
      expect(calls.map((c) => c.op)).toContain("blitFramebuffer");
    });

    it("should hold back the GL canvas while the context is lost", () => {
      const { renderCtx, posted, lose } = mountBitmap();
      posted();
      lose();
      renderCtx.resize(box.construct(0, 0, 200, 100), 1);
      expect(posted().at(-1)).toEqual(["lower2d", "overlay2d", "upper2d"]);
    });

    it("should post every canvas from a new back buffer after a restore", () => {
      const { calls, posted, lose, restore } = mountBitmap();
      posted();
      lose();
      restore();
      expect(posted().at(-1)).toEqual(ALL);
      expect(calls.filter((c) => c.op === "createFramebuffer")).toHaveLength(2);
    });

    it("should post every canvas of a context with no WebGL", () => {
      const { calls, posted } = openBitmap(false);
      expect(posted()).toEqual([["lower2d", "overlay2d", "upper2d"]]);
      expect(calls).toEqual([]);
    });

    it("should post every canvas of a context with no WebGL after a restore", () => {
      const { renderCtx, posted } = openBitmap(false);
      posted();
      renderCtx.restore2D();
      expect(posted()).toEqual([
        ["lower2d", "overlay2d", "upper2d"],
        ["lower2d", "overlay2d", "upper2d"],
      ]);
    });
  });

  describe("clear", () => {
    it("should clear the region of a request, grown by its overscan, only on its canvases", () => {
      const m = mount();
      vi.advanceTimersToNextFrame();
      m.calls.length = 0;
      m.recorder.clear();
      m.renderCtx.loop.set({
        ...glRequest(),
        canvases: ["lower2d"],
        overscan: xy.construct(5, 5),
      });
      vi.advanceTimersToNextFrame();
      const clears = (c: canvasTest.RecordingCanvas) =>
        c.calls.filter(({ op }) => op === "clearRect").map(({ args }) => args);
      expect(clears(m.recorder.lower2d)).toEqual([[-5, -5, 20, 20]]);
      expect(clears(m.recorder.upper2d)).toEqual([]);
      expect(m.count("clear")).toBe(0);
    });
  });

  describe("resize", () => {
    it("should forget the 2D canvas state that the size change cleared", () => {
      const { renderCtx, recorder } = mount();
      renderCtx.lower2d.font = "12px mono";
      renderCtx.resize(box.construct(0, 0, 200, 200), 1);
      recorder.clear();
      renderCtx.lower2d.font = "12px mono";
      expect(recorder.lower2d.calls).toEqual([{ op: "set:font", args: ["12px mono"] }]);
    });
  });

  describe("when the WebGL context is lost", () => {
    it("should cancel the event so that the browser restores the context", () => {
      const m = mount();
      expect(m.lose().defaultPrevented).toBe(true);
    });

    it("should add an error status", () => {
      const m = mount();
      m.lose();
      expect(m.statuses()).toEqual([
        expect.objectContaining({
          variant: "error",
          message: "WebGL context lost",
          description: "Plots draw again once the browser restores the context.",
        }),
      ]);
    });

    it("should hold back renders that draw on the GL canvas", () => {
      const m = mount();
      m.lose();
      const req = glRequest();
      m.renderCtx.loop.set(req);
      vi.advanceTimersToNextFrame();
      expect(req.render).not.toHaveBeenCalled();
    });
  });

  describe.each([
    ["handles", canvasTest.LOST],
    ["no handles", canvasTest.LOST_NO_HANDLES],
  ])("when the canvas mounts on a lost WebGL context that gives %s", (_, lost) => {
    // Clearing the overrides brings the context back, as the browser does before it
    // sends the restore event.
    const mountLost = (os?: runtime.OS) => {
      const m = mount(os, { ...lost });
      const restore = () => {
        for (const name of Object.keys(m.returns)) delete m.returns[name];
        m.restore();
      };
      return { ...m, restore };
    };

    it.each<runtime.OS>(["macOS", "Windows"])("should bootstrap on %s", (os) => {
      const m = mountLost(os);
      expect(m.canvas.state).toMatchObject({ bootstrapped: true, gpuMissing: false });
    });

    it("should hold back GL renders before the loss event arrives", () => {
      const m = mountLost();
      const req = glRequest();
      m.renderCtx.loop.set(req);
      vi.advanceTimersToNextFrame();
      expect(req.render).not.toHaveBeenCalled();
    });

    it("should compile the line programs and draw the held renders on a restore", () => {
      const m = mountLost();
      const req = glRequest();
      m.renderCtx.loop.set(req);
      m.lose();
      const compiled = m.count("createProgram");
      m.restore();
      vi.advanceTimersToNextFrame();
      expect(m.count("createProgram")).toBe(compiled + 2);
      expect(req.render).toHaveBeenCalledOnce();
    });

    it.each<runtime.OS>(["macOS", "Windows"])(
      "should wait for the next restore when a restore loses it again on %s",
      (os) => {
        const m = mount(os);
        m.lose();
        const lostStatuses = m.statuses();
        Object.assign(m.returns, lost);
        m.restore();
        const req = glRequest();
        m.renderCtx.loop.set(req);
        vi.advanceTimersToNextFrame();
        expect(req.render).not.toHaveBeenCalled();
        expect(m.statuses()).toEqual(lostStatuses);
        for (const name of Object.keys(lost)) delete m.returns[name];
        m.lose();
        m.restore();
        vi.advanceTimersToNextFrame();
        expect(req.render).toHaveBeenCalledOnce();
        expect(m.statuses()).toEqual([
          expect.objectContaining({ message: "WebGL context restored" }),
        ]);
      },
    );
  });

  describe("when a shader does not compile at the mount", () => {
    it("should throw the shader log", () => {
      const returns = {
        getShaderParameter: () => false,
        getShaderInfoLog: () => "syntax error",
      };
      expect(() => mount("macOS", returns)).toThrow(
        "failed to compile webgl program: syntax error",
      );
    });
  });

  describe("GL scissor", () => {
    const scissors = (calls: canvasTest.Call[]) =>
      calls.filter((c) => c.op === "scissor").map((c) => c.args);

    it("should draw a scissor inside another only where both boxes overlap", () => {
      const m = mount();
      m.calls.length = 0;
      const outer = m.renderCtx.scissor(box.construct(0, 0, 100, 100), xy.ZERO, ["gl"]);
      const inner = m.renderCtx.scissor(box.construct(50, 0, 100, 100), xy.ZERO, [
        "gl",
      ]);
      expect(scissors(m.calls).at(-1)).toEqual([50, 0, 50, 100]);
      inner();
      outer();
    });

    it("should give two boxes that meet the same edge in device pixels", () => {
      const m = mount();
      m.calls.length = 0;
      m.renderCtx.scissor(box.construct(10.6, 0, 39.9, 100), xy.ZERO, ["gl"])();
      m.renderCtx.scissor(box.construct(50.5, 0, 40, 100), xy.ZERO, ["gl"])();
      const [left, right] = scissors(m.calls) as number[][];
      expect([...left, ...right].every(Number.isInteger)).toBe(true);
      expect(left[0] + left[2]).toBe(right[0]);
    });

    it("should put back the box before it when an inner scissor ends", () => {
      const m = mount();
      const outer = m.renderCtx.scissor(box.construct(0, 0, 60, 100), xy.ZERO, ["gl"]);
      const inner = m.renderCtx.scissor(box.construct(20, 0, 20, 100), xy.ZERO, ["gl"]);
      m.calls.length = 0;
      inner();
      expect(scissors(m.calls)).toEqual([[0, 0, 60, 100]]);
      expect(m.count("disable")).toBe(0);
      outer();
      expect(m.count("disable")).toBe(1);
    });
  });

  describe("clip", () => {
    const A = box.construct(0, 0, 10, 10);
    const B = box.construct(20, 20, 5, 5);
    const ops = (calls: canvasTest.Call[]) =>
      calls.map((c) => c.op).filter((op) => ["save", "clip", "restore"].includes(op));

    it("should clip each 2D canvas to a path of the boxes until it ends", () => {
      const m = mount();
      const rect = vi.spyOn(Path2D.prototype, "rect");
      m.recorder.clear();
      const unclip = m.renderCtx.clip([A, B], ["upper2d", "lower2d"]);
      expect(rect.mock.calls).toEqual([
        [0, 0, 10, 10],
        [20, 20, 5, 5],
        [0, 0, 10, 10],
        [20, 20, 5, 5],
      ]);
      expect(ops(m.recorder.upper2d.calls)).toEqual(["save", "clip"]);
      unclip();
      expect(ops(m.recorder.upper2d.calls)).toEqual(["save", "clip", "restore"]);
      expect(ops(m.recorder.lower2d.calls)).toEqual(["save", "clip", "restore"]);
    });

    it("should scissor WebGL to the box that bounds the boxes", () => {
      const m = mount();
      m.renderCtx.scissor(box.bound([A, B]), xy.ZERO, ["gl"])();
      const bound = m.calls.findLast((c) => c.op === "scissor")?.args;
      m.calls.length = 0;
      const unclip = m.renderCtx.clip([A, B], ["gl"]);
      expect(m.calls.findLast((c) => c.op === "scissor")?.args).toEqual(bound);
      unclip();
      expect(m.count("disable")).toBe(1);
    });

    it("should leave the canvases it does not name alone", () => {
      const m = mount();
      m.recorder.clear();
      m.calls.length = 0;
      m.renderCtx.clip([A], ["upper2d"])();
      expect(ops(m.recorder.lower2d.calls)).toEqual([]);
      expect(m.count("scissor")).toBe(0);
    });
  });

  describe("when the WebGL context is restored", () => {
    it("should increment the generation", () => {
      const m = mount();
      m.lose();
      m.restore();
      expect(m.renderCtx.generation).toBe(1);
    });

    it("should compile the line programs again", () => {
      const m = mount();
      const compiled = m.count("createProgram");
      m.lose();
      m.restore();
      expect(m.count("createProgram")).toBe(compiled + 2);
    });

    it("should compile the clear program again on Windows", () => {
      const m = mount("Windows");
      const compiled = m.count("createProgram");
      m.lose();
      m.restore();
      expect(m.count("createProgram")).toBe(compiled + 3);
    });

    it("should disable the GL state that a new context enables", () => {
      const m = mount();
      m.lose();
      const start = m.calls.length;
      m.restore();
      const disabled = m.calls
        .slice(start)
        .filter((c) => c.op === "disable")
        .map((c) => c.args[0]);
      expect(disabled).toEqual([
        GL_ENUMS.DEPTH_TEST,
        GL_ENUMS.STENCIL_TEST,
        GL_ENUMS.CULL_FACE,
        GL_ENUMS.DITHER,
      ]);
    });

    it("should call each subscribed restore handler", () => {
      const m = mount();
      const handler = vi.fn();
      const removed = vi.fn();
      m.renderCtx.onRestore(handler);
      m.renderCtx.onRestore(removed)();
      m.lose();
      m.restore();
      expect(handler).toHaveBeenCalledOnce();
      expect(removed).not.toHaveBeenCalled();
    });

    it("should render the held GL renders", () => {
      const m = mount();
      m.lose();
      const req = glRequest();
      m.renderCtx.loop.set(req);
      vi.advanceTimersToNextFrame();
      expect(req.render).not.toHaveBeenCalled();
      m.restore();
      vi.advanceTimersToNextFrame();
      expect(req.render).toHaveBeenCalledOnce();
    });

    it("should give each 2D canvas a new bitmap at the device pixel ratio", () => {
      const { renderCtx, recorder, lose, restore } = mount();
      renderCtx.resize(box.construct(0, 0, 100, 100), 2);
      lose();
      recorder.clear();
      restore();
      for (const { calls } of [recorder.lower2d, recorder.upper2d, recorder.overlay2d])
        expect(calls).toEqual([
          { op: "set:width", args: [0] },
          { op: "set:width", args: [200] },
          { op: "reset", args: [] },
          { op: "scale", args: [2, 2] },
        ]);
    });

    it("should rebuild the 2D canvases when the GL restore fails", () => {
      const { recorder, returns, lose, restore } = mount("Windows");
      lose();
      returns.createProgram = () => null;
      recorder.clear();
      restore();
      expect(recorder.lower2d.calls).toContainEqual({ op: "reset", args: [] });
    });

    it("should call each 2D restore handler when the GL restore fails", () => {
      const { renderCtx, returns, lose, restore } = mount("Windows");
      const handler = vi.fn();
      const stop = renderCtx.on2DRestore(handler);
      lose();
      returns.createProgram = () => null;
      restore();
      expect(handler).toHaveBeenCalledOnce();
      stop();
      lose();
      restore();
      expect(handler).toHaveBeenCalledOnce();
    });

    it("should build new text atlases", () => {
      const { renderCtx, lose, restore } = mount();
      canvasTest.atlasSurface();
      const atlas = renderCtx.text.atlas("12px mono", "#ffffff", 1);
      lose();
      restore();
      expect(renderCtx.text.atlas("12px mono", "#ffffff", 1)).not.toBe(atlas);
    });

    it("should replace the error status with a success status", () => {
      const m = mount();
      m.lose();
      const [lost] = m.statuses();
      m.restore();
      expect(m.statuses()).toEqual([
        expect.objectContaining({
          key: lost.key,
          variant: "success",
          message: "WebGL context restored",
        }),
      ]);
    });

    it("should keep holding back GL renders when the restore fails", () => {
      const m = mount();
      m.lose();
      m.returns.createProgram = () => null;
      m.restore();
      const req = glRequest();
      m.renderCtx.loop.set(req);
      vi.advanceTimersToNextFrame();
      expect(req.render).not.toHaveBeenCalled();
      expect(m.statuses().at(-1)).toEqual(
        expect.objectContaining({
          variant: "error",
          message: "Failed to restore WebGL context",
        }),
      );
    });
  });

  describe("render stats", () => {
    const TIMER_EXTENSION = { TIME_ELAPSED_EXT: 101, GPU_DISJOINT_EXT: 102 };

    const mountTimed = () => {
      const m = mount();
      m.returns.getExtension = () => TIMER_EXTENSION;
      m.returns.createQuery = () => ({});
      return m;
    };

    it("should count a series upload as one create, one upload, and its bytes", () => {
      const m = mount();
      m.renderCtx.enableStats(true);
      m.renderCtx.buffers.update(new Series(new Float32Array([1, 2, 3])));
      expect(m.renderCtx.stats.read().outside).toMatchObject({
        created: 1,
        uploads: 1,
        bytes: 12,
      });
    });

    it("should count a create again for a series that uploads after a restore", () => {
      const m = mount();
      m.renderCtx.enableStats(true);
      const s = new Series(new Float32Array([1, 2, 3]));
      m.renderCtx.buffers.update(s);
      m.lose();
      m.restore();
      expect(m.renderCtx.generation).toBe(1);
      // Drop the counts of the programs that a restore builds again.
      m.renderCtx.stats.read(true);
      m.renderCtx.buffers.update(s);
      expect(m.renderCtx.stats.read().outside).toMatchObject({
        created: 1,
        uploads: 1,
        bytes: 12,
      });
    });

    it("should count a buffer that a series deletes", () => {
      const m = mount();
      m.renderCtx.enableStats(true);
      const s = new Series(new Float32Array([1, 2, 3]));
      s.acquire();
      m.renderCtx.buffers.update(s);
      s.release();
      expect(m.renderCtx.stats.read().outside.deleted).toBe(1);
    });

    it("should count nothing while stats are off", () => {
      const m = mount();
      m.renderCtx.buffers.update(new Series(new Float32Array([1, 2, 3])));
      m.renderCtx.upper2d.fillText("a", 0, 0);
      expect(m.renderCtx.stats.read().outside).toMatchObject({
        created: 0,
        uploads: 0,
        text: 0,
      });
    });

    it("should count each text draw on a 2D canvas once", () => {
      const m = mount();
      m.renderCtx.enableStats(true);
      m.renderCtx.upper2d.fillText("a", 0, 0);
      m.renderCtx.lower2d.fillText("b", 0, 0);
      m.renderCtx.upper2d.setTransform(scale.XY.translate(1, 1));
      m.renderCtx.upper2d.fillText("c", 0, 0);
      expect(m.renderCtx.stats.read().outside.text).toBe(3);
    });

    it("should time the GPU work of a frame when the context can", () => {
      const m = mountTimed();
      m.renderCtx.enableStats(true);
      m.renderCtx.loop.set(glRequest());
      vi.advanceTimersToNextFrame();
      expect(m.count("beginQuery")).toBe(1);
      expect(m.renderCtx.stats.read().frames.map((f) => f.gpuTimed)).toEqual([true]);
    });

    it("should time nothing when the context has no timer extension", () => {
      const m = mount();
      m.renderCtx.enableStats(true);
      m.renderCtx.loop.set(glRequest());
      vi.advanceTimersToNextFrame();
      expect(m.count("beginQuery")).toBe(0);
      expect(m.renderCtx.stats.read().frames.map((f) => f.gpuTimed)).toEqual([false]);
    });

    it("should look for the timer extension only once stats are on", () => {
      const m = mountTimed();
      expect(m.count("getExtension")).toBe(0);
      m.renderCtx.enableStats(true);
      expect(m.count("getExtension")).toBe(1);
    });

    it("should delete the queries of the timer when stats turn off", () => {
      const m = mountTimed();
      m.renderCtx.enableStats(true);
      m.renderCtx.loop.set(glRequest());
      vi.advanceTimersToNextFrame();
      m.renderCtx.enableStats(false);
      expect(m.count("deleteQuery")).toBe(1);
      expect(m.renderCtx.stats.gpu).toBeNull();
    });

    it("should drop the timer when the context is lost, and build it again on restore", () => {
      const m = mountTimed();
      m.renderCtx.enableStats(true);
      m.renderCtx.loop.set(glRequest());
      vi.advanceTimersToNextFrame();
      m.lose();
      expect(m.count("deleteQuery")).toBe(1);
      expect(m.renderCtx.stats.gpu).toBeNull();
      m.restore();
      m.renderCtx.loop.set(glRequest());
      vi.advanceTimersToNextFrame();
      expect(m.count("getExtension")).toBe(2);
      expect(m.count("beginQuery")).toBe(2);
    });

    it("should turn stats on and read them through the canvas method", () => {
      const m = mount();
      expect(m.canvas.renderStats({ enabled: true })?.enabled).toBe(true);
      m.renderCtx.loop.set(glRequest());
      vi.advanceTimersToNextFrame();
      const report = m.canvas.renderStats({ reset: true });
      expect(render.statsReportZ.parse(report)).toEqual(report);
      expect(report?.requests.plot.renders).toBe(1);
      expect(m.canvas.renderStats({})?.requests).toEqual({});
    });
  });
});
