// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";
import { assert, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { aetherTest } from "@/aether/testutil";
import { mountCanvas } from "@/testutil/internal";
import { canvas } from "@/vis/canvas/aether";
import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const readerStateZ = z.object({});

/** Keeps the pointer context it reads, so a spec can check what the leaf wrote. */
class Reader extends aether.Leaf<typeof readerStateZ> {
  static readonly TYPE = "test.PointerReader";
  override schema = readerStateZ;
  pointer: render.PointerContext | null = null;

  override afterUpdate(ctx: aether.Context): void {
    this.pointer = render.PointerContext.use(ctx);
  }
}

/** Reads the GL context of its canvas, as a line plot does. */
class GLReader extends aether.Leaf<typeof readerStateZ> {
  static readonly TYPE = "test.GLReader";
  override schema = readerStateZ;

  override afterUpdate(ctx: aether.Context): void {
    render.GLContext.use(ctx);
  }
}

const CANVAS_PATH = [aetherTest.ROOT_KEY, "canvas"];

const REGION = box.construct(0, 0, 60, 40);

/** Mounts a canvas with no WebGL inside a full one, as a dialog's canvas is. */
const mountNested = () => {
  const outer = mountCanvas({
    registry: { [Reader.TYPE]: Reader, [GLReader.TYPE]: GLReader },
  });
  const recorder = canvasTest.record();
  const getContext = vi.fn();
  const surface = (raw: canvasTest.RecordedContext) => ({
    width: 0,
    height: 0,
    getContext: (type: string) => {
      getContext(type);
      return raw;
    },
  });
  const path = [...outer.path, "inner"];
  outer.stack.driver.update(path, canvas.Canvas.TYPE, {
    bootstrap: true,
    webgl: false,
    lower2dCanvas: surface(recorder.lower2d.raw),
    upper2dCanvas: surface(recorder.upper2d.raw),
    overlay2dCanvas: surface(recorder.overlay2d.raw),
    region: REGION,
    dpr: 2,
    os: "macOS",
  });
  const inner = outer.stack.driver.find<canvas.Canvas>(path);
  assert(inner.renderCtx != null);
  const restore = () => {
    outer.glCanvas.dispatchEvent(new Event("webglcontextlost", { cancelable: true }));
    outer.glCanvas.dispatchEvent(new Event("webglcontextrestored"));
  };
  const { renderCtx } = inner;
  return { outer, path, inner, renderCtx, recorder, getContext, restore };
};

describe("Canvas", () => {
  it("should publish the pointer to a canvas built again with bootstrapped set", () => {
    const driver = aetherTest.createDriver({
      ...canvas.REGISTRY,
      [Reader.TYPE]: Reader,
    });
    // A store that attaches again sends each component its last state, so the canvas
    // gets no bootstrap.
    driver.update(CANVAS_PATH, canvas.Canvas.TYPE, {
      bootstrapped: true,
      dpr: 1,
      region: box.ZERO,
      os: "macOS",
    });
    driver.update([...CANVAS_PATH, "reader"], Reader.TYPE, {});
    const state = { position: { x: 1, y: 2 }, target: ["plot"] };
    driver.update([...CANVAS_PATH, "pointer"], canvas.Pointer.TYPE, state);
    const reader = driver.find<Reader>([...CANVAS_PATH, "reader"]);
    expect(reader.pointer?.value).toEqual(state);
  });

  describe("without WebGL", () => {
    it("should ask only for 2D contexts, and report no missing GPU", () => {
      const { inner, getContext } = mountNested();
      expect(getContext.mock.calls).toEqual([["2d"], ["2d"], ["2d"]]);
      expect(inner.state).toMatchObject({ bootstrapped: true, gpuMissing: false });
    });

    it("should size its canvases to its own region", () => {
      const { renderCtx } = mountNested();
      expect(renderCtx.region).toEqual(REGION);
      const { lower2dCanvas, upper2dCanvas, overlay2dCanvas } = renderCtx;
      for (const c of [lower2dCanvas, upper2dCanvas, overlay2dCanvas])
        expect([c.width, c.height]).toEqual([120, 80]);
    });

    it("should give its children its own context", () => {
      const { outer, renderCtx } = mountNested();
      expect(renderCtx).not.toBe(outer.canvas.renderCtx);
      expect(renderCtx).not.toBeInstanceOf(render.GLContext);
    });

    it("should draw when the canvas around it has no GPU", () => {
      const outer = mountCanvas({ gpuMissing: true });
      const recorder = canvasTest.record();
      const path = [...outer.path, "inner"];
      outer.stack.driver.update(path, canvas.Canvas.TYPE, {
        bootstrap: true,
        webgl: false,
        lower2dCanvas: { getContext: () => recorder.lower2d.raw },
        upper2dCanvas: { getContext: () => recorder.upper2d.raw },
        overlay2dCanvas: { getContext: () => recorder.overlay2d.raw },
        region: REGION,
        dpr: 1,
        os: "macOS",
      });
      const inner = outer.stack.driver.find<canvas.Canvas>(path);
      expect(outer.canvas.renderCtx).toBeNull();
      expect(inner.renderCtx).toBeInstanceOf(render.Context);
    });

    it("should refuse a component that draws with WebGL", () => {
      const { outer, path } = mountNested();
      const mount = (parent: string[]) => (): void =>
        outer.stack.driver.update([...parent, "gl"], GLReader.TYPE, {});
      expect(mount(outer.path)).not.toThrow();
      expect(mount(path)).toThrow(
        "Tried to draw with WebGL on a canvas that has only 2D canvases",
      );
    });

    it("should rebuild its canvases when the canvas around it restores", () => {
      const { recorder, renderCtx, restore } = mountNested();
      const handler = vi.fn();
      renderCtx.on2DRestore(handler);
      recorder.clear();
      restore();
      expect(recorder.upper2d.calls).toContainEqual({ op: "reset", args: [] });
      expect(recorder.lower2d.calls).toContainEqual({ op: "reset", args: [] });
      expect(handler).toHaveBeenCalledOnce();
    });

    it("should stop following the canvas around it once deleted", () => {
      const { outer, path, recorder, restore } = mountNested();
      outer.stack.driver.delete(path);
      recorder.clear();
      restore();
      expect(recorder.upper2d.calls).toEqual([]);
    });
  });
});
