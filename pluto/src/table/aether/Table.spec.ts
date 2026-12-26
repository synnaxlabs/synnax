// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type xy } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { table } from "@/table/aether";
import { telemTest } from "@/telem/aether/testutil";
import {
  describeChildRenders,
  type MountChild,
  renderAether,
} from "@/testutil/internal";
import { bandStrip } from "@/vis/bandStrip/aether";
import { canvasTest } from "@/vis/render/testutil";
import { stringValue } from "@/vis/stringValue/aether";
import { value } from "@/vis/value/aether";

const REGION = box.construct({ x: 100, y: 50 }, { width: 400, height: 300 });

const cell = (x: number, y: number, width = 60, height = 30): box.Box =>
  box.construct({ x, y }, { width, height });

// clip makes each drawn cell scissor its own box, which is how drawn() sees it. A cell
// with no text draws nothing, so each cell shows a value.
const cellChild = (b: box.Box): MountChild => ({
  type: value.Value.TYPE,
  state: {
    box: b,
    clip: true,
    telem: telemTest.stringSourceSpec(telemTest.source<string>("1")),
  },
});

const mount = (
  cells: Record<string, box.Box>,
  state: Partial<z.input<typeof table.tableStateZ>> = {},
) => {
  const recorder = canvasTest.record();
  const h = renderAether(table.Table, {
    state: { region: REGION, ...state },
    render: recorder,
    registry: value.REGISTRY,
    children: Object.fromEntries(
      Object.entries(cells).map(([key, b]) => [key, cellChild(b)]),
    ),
  });
  const draw = (): void => {
    recorder.clear();
    h.component.render();
  };
  const drawn = (): box.Box[] =>
    recorder.upper2d.calls
      .filter((c) => c.op === "scissor")
      .map((c) => c.args[0] as box.Box);
  const origin = (): xy.XY => {
    // The recorder's device pixel ratio is 1, so the translation is in drawing units.
    const set = recorder.upper2d.raw.calls.find((c) => c.op === "setTransform");
    if (set == null) throw new Error("no cell drew");
    const [, , , , x, y] = set.args as number[];
    return { x, y };
  };
  return { h, recorder, draw, drawn, origin };
};

describe("aether Table", () => {
  describe("priority", () => {
    describeChildRenders(table.Table, { region: REGION });
  });

  describe("origin", () => {
    it("draws cells relative to the top left of the region", () => {
      const { draw, origin } = mount({ a: cell(0, 0) });
      draw();
      expect(origin()).toEqual(box.topLeft(REGION));
    });

    it("shifts the origin back by the scroll offset", () => {
      const { draw, origin } = mount(
        { a: cell(40, 120) },
        { scroll: { x: 40, y: 120 } },
      );
      draw();
      expect(origin()).toEqual({ x: 100 - 40, y: 50 - 120 });
    });

    it("adds the offset to the origin, and takes the scroll from it", () => {
      const { h, draw, origin } = mount({ a: cell(0, 0) }, { offset: { x: 30, y: 7 } });
      draw();
      expect(origin()).toEqual({ x: 130, y: 57 });
      h.setState((p) => ({ ...p, scroll: { x: 10, y: 20 } }));
      draw();
      expect(origin()).toEqual({ x: 120, y: 37 });
    });

    it("moves the origin when the scroll changes", () => {
      const { h, draw, origin } = mount({ a: cell(0, 0) });
      h.setState((p) => ({ ...p, scroll: { x: 10, y: 20 } }));
      draw();
      expect(origin()).toEqual({ x: 90, y: 30 });
    });
  });

  describe("clipping", () => {
    it("leaves the clip to the loop", () => {
      const { recorder, draw } = mount({ a: cell(0, 0) });
      draw();
      expect(recorder.scissorCalls).toEqual([]);
    });

    it("asks the loop to draw in the region while scrolled", () => {
      const { recorder, h } = mount({ a: cell(40, 120) });
      recorder.clear();
      h.setState((p) => ({ ...p, scroll: { x: 40, y: 120 } }));
      expect(recorder.loopCalls.at(-1)?.args[0].region).toEqual(REGION);
    });
  });

  describe("culling", () => {
    it("draws every cell inside the region", () => {
      const boxes = { a: cell(0, 0), b: cell(60, 0), c: cell(0, 30) };
      const { draw, drawn } = mount(boxes);
      draw();
      expect(drawn()).toEqual([boxes.a, boxes.b, boxes.c]);
    });

    it("skips a cell past the bottom of the region", () => {
      const boxes = { a: cell(0, 0), b: cell(0, 400) };
      const { draw, drawn } = mount(boxes);
      draw();
      expect(drawn()).toEqual([boxes.a]);
    });

    it("skips a cell past the right of the region", () => {
      const boxes = { a: cell(0, 0), b: cell(500, 0) };
      const { draw, drawn } = mount(boxes);
      draw();
      expect(drawn()).toEqual([boxes.a]);
    });

    it("draws a cell that only partly overlaps the region", () => {
      // The value centers its text, so the top 20 px of the cell hold it.
      const boxes = { a: cell(0, 280) };
      const { draw, drawn } = mount(boxes);
      draw();
      expect(drawn()).toEqual([boxes.a]);
    });

    it("skips a cell that only touches the edge of the region", () => {
      const boxes = { a: cell(0, 300) };
      const { draw, drawn } = mount(boxes);
      draw();
      expect(drawn()).toEqual([]);
    });

    it("draws a cell the scroll brings into view", () => {
      const boxes = { a: cell(0, 400) };
      const { h, draw, drawn } = mount(boxes);
      draw();
      expect(drawn()).toEqual([]);
      h.setState((p) => ({ ...p, scroll: { x: 0, y: 200 } }));
      draw();
      expect(drawn()).toEqual([boxes.a]);
    });

    it("skips a cell the offset takes out of view until it scrolls back", () => {
      const boxes = { a: cell(0, 250) };
      const { h, draw, drawn } = mount(boxes, { offset: { x: 0, y: 60 } });
      draw();
      expect(drawn()).toEqual([]);
      h.setState((p) => ({ ...p, scroll: { x: 0, y: 60 } }));
      draw();
      expect(drawn()).toEqual([boxes.a]);
    });

    it("skips a cell the scroll takes out of view", () => {
      const boxes = { a: cell(0, 0), b: cell(0, 250) };
      const { h, draw, drawn } = mount(boxes);
      draw();
      expect(drawn()).toEqual([boxes.a, boxes.b]);
      h.setState((p) => ({ ...p, scroll: { x: 0, y: 200 } }));
      draw();
      expect(drawn()).toEqual([boxes.b]);
    });
  });

  describe("text style", () => {
    it("shares the style of the first cell that has one", () => {
      const recorder = canvasTest.record();
      const h = renderAether(table.Table, {
        state: { region: REGION },
        render: recorder,
        registry: { ...value.REGISTRY, ...bandStrip.REGISTRY },
        children: {
          bar: {
            type: bandStrip.BandStrip.TYPE,
            state: { box: cell(0, 0, 60, 3), scale: { bands: [], smooth: false } },
          },
          a: cellChild(cell(0, 0)),
        },
      });
      recorder.clear();
      h.component.render();
      const ops = recorder.upper2d.calls.map(({ op }) => op);
      expect(ops.indexOf("set:font")).toBeGreaterThanOrEqual(0);
      expect(ops.indexOf("set:font")).toBeLessThan(ops.indexOf("scissor"));
    });
  });

  describe("hidden cells", () => {
    it("draws nothing for a hidden cell", () => {
      const boxes = { a: cell(0, 0), b: cell(60, 0) };
      const { draw, drawn } = mount(boxes, { hidden: ["a"] });
      draw();
      expect(drawn()).toEqual([boxes.b]);
    });

    it("draws a cell again once it is no longer hidden", () => {
      const boxes = { a: cell(0, 0), b: cell(60, 0) };
      const { h, draw, drawn } = mount(boxes, { hidden: ["a"] });
      h.setState((p) => ({ ...p, hidden: [] }));
      draw();
      expect(drawn()).toEqual([boxes.a, boxes.b]);
    });
  });

  describe("visibility", () => {
    it("draws no cells while hidden", () => {
      const { draw, drawn } = mount({ a: cell(0, 0) }, { visible: false });
      draw();
      expect(drawn()).toEqual([]);
    });

    it("leaves the canvas on becoming hidden", () => {
      const { recorder, h } = mount({ a: cell(0, 0) });
      recorder.clear();
      h.setState((p) => ({ ...p, visible: false }));
      expect(recorder.removeCalls).toEqual([`${table.Table.TYPE}-${h.component.key}`]);
    });

    it("leaves the canvas on delete", () => {
      const { recorder, h } = mount({ a: cell(0, 0) });
      recorder.clear();
      h.unmount();
      expect(recorder.removeCalls).toEqual([`${table.Table.TYPE}-${h.component.key}`]);
    });
  });

  describe("render requests", () => {
    it("requests a render when the state changes", () => {
      const { recorder, h } = mount({ a: cell(0, 0) });
      recorder.clear();
      h.setState((p) => ({ ...p, scroll: { x: 0, y: 10 } }));
      expect(recorder.loopCalls).toHaveLength(1);
    });

    it("asks the loop to clear its region on the 2D canvases only", () => {
      const { recorder, h } = mount({ a: cell(0, 0) }, { clearOverScan: 5 });
      recorder.clear();
      h.setState((p) => ({ ...p, scroll: { x: 0, y: 10 } }));
      expect(recorder.loopCalls[0].args[0]).toMatchObject({
        region: REGION,
        overscan: { x: 5, y: 5 },
        canvases: ["upper2d", "lower2d"],
      });
    });

    it("requests no render while hidden", () => {
      const { recorder, h } = mount({ a: cell(0, 0) });
      recorder.clear();
      h.setState((p) => ({ ...p, visible: false }));
      h.setState((p) => ({ ...p, scroll: { x: 0, y: 10 } }));
      expect(recorder.loopCalls).toHaveLength(0);
    });
  });

  it("draws a text cell", () => {
    const recorder = canvasTest.record();
    const h = renderAether(table.Table, {
      state: { region: REGION },
      render: recorder,
      registry: stringValue.REGISTRY,
      children: {
        a: {
          type: stringValue.StringValue.TYPE,
          state: {
            box: cell(0, 0),
            telem: telemTest.stringSourceSpec(telemTest.source<string>("Open")),
          },
        },
      },
    });
    recorder.clear();
    h.component.render();
    const drawn = recorder.upper2d.calls.filter(({ op }) => op === "fillText");
    expect(drawn.map(({ args }) => args[0])).toEqual(["Open"]);
  });

  describe("cell failures", () => {
    it("reports a failing cell instead of throwing", () => {
      const { h, draw } = mount({ a: cell(0, 0) });
      vi.spyOn(h.child<value.Value>("a"), "draw").mockImplementation(() => {
        throw new Error("cell blew up");
      });
      expect(() => draw()).not.toThrow();
      expect(h.providers.status?.state.statuses.at(-1)?.message).toEqual(
        "Failed to render table",
      );
    });

    it("draws the cells after a failing cell", () => {
      const { h, draw, drawn } = mount({ a: cell(0, 0), b: cell(0, 30) });
      vi.spyOn(h.child<value.Value>("a"), "draw").mockImplementation(() => {
        throw new Error("cell blew up");
      });
      draw();
      expect(drawn()).toEqual([cell(0, 30)]);
    });
  });
});
