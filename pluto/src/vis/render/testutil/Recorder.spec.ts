// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, scale, xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const REQUEST: render.Request = {
  key: "key",
  priority: "high",
  canvases: ["lower2d"],
  region: box.ZERO,
  render: () => {},
};

interface DrawableCtx {
  fillRect(x: number, y: number, w: number, h: number): void;
  strokeStyle: string;
  beginPath(): void;
  closePath(): void;
}

describe("canvasTest.record", () => {
  describe("2D context recording", () => {
    it("records a method call as { op, args }", () => {
      const r = canvasTest.record();
      const ctx = r.upper2d as unknown as DrawableCtx;
      ctx.fillRect(1, 2, 3, 4);
      expect(r.upper2d.calls).toEqual([{ op: "fillRect", args: [1, 2, 3, 4] }]);
    });

    it("records property assignments under set:<prop>", () => {
      const r = canvasTest.record();
      const ctx = r.lower2d as unknown as DrawableCtx;
      ctx.strokeStyle = "red";
      expect(r.lower2d.calls).toEqual([{ op: "set:strokeStyle", args: ["red"] }]);
    });

    it("preserves property reads after assignment", () => {
      const r = canvasTest.record();
      const ctx = r.upper2d as unknown as DrawableCtx;
      ctx.strokeStyle = "red";
      expect(ctx.strokeStyle).toBe("red");
    });

    it("records multiple calls in encounter order across both 2D contexts", () => {
      const r = canvasTest.record();
      const upper = r.upper2d as unknown as DrawableCtx;
      const lower = r.lower2d as unknown as DrawableCtx;
      upper.beginPath();
      lower.fillRect(0, 0, 10, 10);
      upper.closePath();
      expect(r.upper2d.calls).toEqual([
        { op: "beginPath", args: [] },
        { op: "closePath", args: [] },
      ]);
      expect(r.lower2d.calls).toEqual([{ op: "fillRect", args: [0, 0, 10, 10] }]);
    });

    it("records the transform a canvas sets before the shapes it draws", () => {
      const r = canvasTest.record();
      r.lower2d.setTransform(scale.XY.translate(2, 3));
      r.lower2d.fillRect(1, 1, 2, 2);
      expect(r.lower2d.calls).toEqual([
        { op: "setTransform", args: [1, 0, 0, 1, 2, 3] },
        { op: "fillRect", args: [1, 1, 2, 2] },
      ]);
    });

    it("records a linear gradient and the stops added to it", () => {
      const r = canvasTest.record();
      r.upper2d.createLinearGradient(0, 0, 10, 0).addColorStop(1, "#fff");
      expect(r.upper2d.calls).toEqual([
        { op: "createLinearGradient", args: [0, 0, 10, 0] },
        { op: "addColorStop", args: [1, "#fff"] },
      ]);
    });

    it("measures each character 8 wide and text 12 tall", () => {
      const r = canvasTest.record();
      expect(r.lower2d.textDimensions("abcd")).toEqual({ width: 32, height: 12 });
      expect(r.text.width("abcd", "12px mono")).toEqual(32);
    });

    it("measures empty text as no ink, as a canvas does", () => {
      const r = canvasTest.record();
      expect(r.lower2d.textDimensions("")).toEqual({ width: 0, height: 0 });
    });
  });

  describe("scissor / erase / loop recording", () => {
    it("records scissor calls with region, overScan, and canvases", () => {
      const r = canvasTest.record();
      const region = box.construct({ x: 0, y: 0 }, { x: 10, y: 10 });
      r.scissor(region, xy.construct({ x: 1, y: 2 }), ["upper2d"]);
      expect(r.scissorCalls).toEqual([
        { region, overScan: { x: 1, y: 2 }, canvases: ["upper2d"] },
      ]);
    });

    it("records loop.set calls with their request", () => {
      const r = canvasTest.record();
      r.loop.set(REQUEST);
      expect(r.loopCalls).toEqual([{ args: [REQUEST] }]);
    });

    it("records the keys of loop.remove calls", () => {
      const r = canvasTest.record();
      r.loop.remove("a");
      r.loop.remove("b");
      expect(r.removeCalls).toEqual(["a", "b"]);
    });
  });

  describe("clear", () => {
    it("resets every recording", () => {
      const r = canvasTest.record();
      const ctx = r.upper2d as unknown as DrawableCtx;
      ctx.fillRect(0, 0, 1, 1);
      r.scissor(box.ZERO);
      r.loop.set(REQUEST);
      r.loop.remove("a");
      r.clear();
      expect(r.upper2d.calls).toHaveLength(0);
      expect(r.scissorCalls).toHaveLength(0);
      expect(r.loopCalls).toHaveLength(0);
      expect(r.removeCalls).toHaveLength(0);
    });
  });

  describe("resize", () => {
    it("updates region and dpr", () => {
      const r = canvasTest.record();
      const region = box.construct({ x: 0, y: 0 }, { x: 100, y: 200 });
      r.resize(region, 2);
      expect(r.region).toEqual(region);
      expect(r.dpr).toBe(2);
    });
  });
});

describe("canvasTest.replayTransforms", () => {
  const ZOOM = scale.XY.magnify(xy.construct(2, 2));
  const ZOOMED = [2, 0, 0, 2, 0, 0];
  const NESTED = scale.XY.magnify(xy.construct(3, 3));
  const IDENTITY = canvasTest.IDENTITY_TRANSFORM;

  const transforms = (r: canvasTest.Recorder): number[][] =>
    canvasTest
      .replayTransforms(r.upper2d.calls)
      .draws.map(({ transform }) => transform);

  it("draws at identity before any transform is set", () => {
    const r = canvasTest.record();
    r.upper2d.fillText("a", 0, 0);
    expect(transforms(r)).toEqual([IDENTITY]);
  });

  it("draws under the transform that setTransform sets", () => {
    const r = canvasTest.record();
    r.upper2d.setTransform(ZOOM);
    r.upper2d.fillText("a", 0, 0);
    expect(transforms(r)).toEqual([ZOOMED]);
  });

  it("returns to the transform of the save on restore", () => {
    const r = canvasTest.record();
    r.upper2d.save();
    r.upper2d.setTransform(ZOOM);
    r.upper2d.fillText("a", 0, 0);
    r.upper2d.restore();
    r.upper2d.fillText("b", 0, 0);
    expect(transforms(r)).toEqual([ZOOMED, IDENTITY]);
  });

  it("returns a nested save to the transform of the save around it", () => {
    const r = canvasTest.record();
    r.upper2d.save();
    r.upper2d.setTransform(ZOOM);
    r.upper2d.save();
    r.upper2d.setTransform(NESTED);
    r.upper2d.fillText("a", 0, 0);
    r.upper2d.restore();
    r.upper2d.fillText("b", 0, 0);
    r.upper2d.restore();
    r.upper2d.fillText("c", 0, 0);
    expect(transforms(r)).toEqual([[3, 0, 0, 3, 0, 0], ZOOMED, IDENTITY]);
  });

  it("counts each save that no restore follows", () => {
    const r = canvasTest.record();
    r.upper2d.save();
    r.upper2d.save();
    r.upper2d.restore();
    expect(canvasTest.replayTransforms(r.upper2d.calls).depth).toEqual(1);
  });

  it("lists only the calls that place a path point or paint", () => {
    const r = canvasTest.record();
    r.upper2d.line({
      stroke: "#ff0000",
      lineWidth: 1,
      lineDash: 0,
      start: xy.ZERO,
      end: xy.construct(1, 1),
    });
    const { draws } = canvasTest.replayTransforms(r.upper2d.calls);
    expect(draws.map(({ op }) => op)).toEqual(["moveTo", "lineTo", "stroke"]);
  });
});
