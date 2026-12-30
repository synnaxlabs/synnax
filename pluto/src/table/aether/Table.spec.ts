// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { table } from "@/table/aether";
import { LOADING_STATUS } from "@/telem/aether/telem";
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

// The last row and the last column start past the edge of the region.
const COLUMNS = { A: 60, B: 340, C: 60 };
const ROWS = { "1": 30, "2": 270, "3": 30 };

const lanes = (sizes: Record<string, number>) =>
  Object.entries(sizes).map(([key, size]) => ({ key, size }));

const cellChild = (at: string, children: Record<string, MountChild>): MountChild => ({
  type: table.Cell.TYPE,
  state: { column: at[0], row: at[1] },
  children,
});

const size = { width: 60, height: 30 };

// A value with no text draws nothing, so each cell shows one.
const createNumber = (
  source = telemTest.source<number>(1),
  state: Record<string, unknown> = {},
): MountChild => ({
  type: value.Value.TYPE,
  state: {
    box: box.construct(xy.ZERO, size),
    ...state,
    clip: true,
    telem: telemTest.numberSourceSpec(source),
  },
});

const createText = (source: telemTest.TestSource<string>): MountChild => ({
  type: stringValue.StringValue.TYPE,
  state: {
    box: box.construct(xy.ZERO, size),
    telem: telemTest.stringSourceSpec(source),
  },
});

const valueKey = (at: string): string => `${at}-value`;

/**
 * Mounts a table with a number in each cell named, such as "A1", or in the children
 * given.
 */
const mount = (
  cells: string[] | Record<string, MountChild>,
  state: Partial<z.input<typeof table.tableStateZ>> = {},
) => {
  const recorder = canvasTest.record();
  const h = renderAether(table.Table, {
    state: { region: REGION, columns: lanes(COLUMNS), rows: lanes(ROWS), ...state },
    render: recorder,
    registry: { ...table.REGISTRY, ...value.REGISTRY },
    children: Array.isArray(cells)
      ? Object.fromEntries(
          cells.map((at) => [at, cellChild(at, { [valueKey(at)]: createNumber() })]),
        )
      : cells,
  });
  const draw = (): void => {
    recorder.clear();
    h.component.render();
  };
  // Where the top left of each cell drawn is on the canvas. The recorder's device pixel
  // ratio is 1, so a translation is in drawing units.
  const drawn = (): xy.XY[] =>
    recorder.upper2d.raw.calls
      .filter(({ op }) => op === "setTransform")
      .map(({ args }) => ({ x: Number(args[4]), y: Number(args[5]) }));
  const valueOf = (at: string): value.Value => {
    const found = h.child<table.Cell>(at).getChild<value.Value>(valueKey(at));
    if (found == null) throw new Error(`no value in ${at}`);
    return found;
  };
  return { h, recorder, draw, drawn, valueOf };
};

describe("aether Table", () => {
  describe("priority", () => {
    describeChildRenders(table.Table, { region: REGION });
  });

  describe("placement", () => {
    it("draws a cell where its column and its row start", () => {
      const { draw, drawn } = mount(["A1", "B1", "A2", "B2"]);
      draw();
      expect(drawn()).toEqual([
        { x: 100, y: 50 },
        { x: 160, y: 50 },
        { x: 100, y: 80 },
        { x: 160, y: 80 },
      ]);
    });

    it("moves the cells after a column and a row that change size", () => {
      const { h, draw, drawn } = mount(["A1", "B2"]);
      h.setState((p) => ({
        ...p,
        columns: lanes({ ...COLUMNS, A: 75 }),
        rows: lanes({ ...ROWS, "1": 40 }),
      }));
      draw();
      expect(drawn()).toEqual([
        { x: 100, y: 50 },
        { x: 175, y: 90 },
      ]);
    });

    it("moves the cells of a column to its new place", () => {
      const { h, draw, drawn } = mount(["A1", "B1"]);
      h.setState((p) => ({ ...p, columns: lanes({ B: 340, A: 60 }) }));
      draw();
      expect(drawn()).toEqual([
        { x: 440, y: 50 },
        { x: 100, y: 50 },
      ]);
    });

    it("draws nothing for a cell in a row that is gone", () => {
      const { h, draw, drawn } = mount(["A1", "A2"]);
      h.setState((p) => ({ ...p, rows: lanes({ "2": 270 }) }));
      draw();
      expect(drawn()).toEqual([{ x: 100, y: 50 }]);
    });

    it("adds the offset to each place, and takes the scroll from it", () => {
      const { h, draw, drawn } = mount(["A1"], { offset: { x: 30, y: 7 } });
      draw();
      expect(drawn()).toEqual([{ x: 130, y: 57 }]);
      h.setState((p) => ({ ...p, scroll: { x: 10, y: 20 } }));
      draw();
      expect(drawn()).toEqual([{ x: 120, y: 37 }]);
    });
  });

  describe("frozen cells", () => {
    // Column A and row 1 stay in view, after strips of 20 px.
    const FROZEN = {
      inset: 20,
      offset: { x: 20, y: 20 },
      frozen: { x: COLUMNS.A, y: ROWS["1"] },
    };

    it("draws each cell in its place before the table scrolls", () => {
      const { draw, drawn } = mount(["A1", "B1", "A2", "B2"], FROZEN);
      draw();
      expect(drawn()).toEqual([
        { x: 120, y: 70 },
        { x: 180, y: 70 },
        { x: 120, y: 100 },
        { x: 180, y: 100 },
      ]);
    });

    it("scrolls each cell only along the axis where it does not stay", () => {
      const scroll = { x: 40, y: 10 };
      const { draw, drawn } = mount(["A1", "B1", "A2", "B2"], { ...FROZEN, scroll });
      draw();
      expect(drawn()).toEqual([
        { x: 120, y: 70 },
        { x: 140, y: 70 },
        { x: 120, y: 90 },
        { x: 140, y: 90 },
      ]);
    });

    it("cuts a cell where it scrolls under the ones that stay", () => {
      const { recorder, draw } = mount(["B2"], {
        ...FROZEN,
        scroll: { x: 40, y: 10 },
      });
      draw();
      const [cut] = recorder.upper2d.calls.filter(({ op }) => op === "scissor");
      expect(box.topLeft(cut.args[0] as box.Box)).toEqual({ x: 180, y: 100 });
    });

    it("skips a cell that is under the ones that stay", () => {
      const { draw, drawn } = mount(["A1", "A2"], {
        ...FROZEN,
        scroll: { x: 0, y: 270 },
      });
      draw();
      expect(drawn()).toEqual([{ x: 120, y: 70 }]);
    });

    it("keeps them with the table until the table meets the strips", () => {
      const { h, draw, drawn } = mount(["A1"], { ...FROZEN, offset: { x: 80, y: 50 } });
      h.setState((p) => ({ ...p, scroll: { x: 25, y: 10 } }));
      draw();
      expect(drawn()).toEqual([{ x: 155, y: 90 }]);
      h.setState((p) => ({ ...p, scroll: { x: 90, y: 90 } }));
      draw();
      expect(drawn()).toEqual([{ x: 120, y: 70 }]);
    });
  });

  describe("merged cells", () => {
    // Column A stays in view, after a strip of 20 px.
    const FROZEN = {
      inset: 20,
      offset: { x: 20, y: 20 },
      frozen: { x: COLUMNS.A, y: 0 },
    };

    /**
     * A number at the right of a merged cell of one row, as wide as what shows of it.
     */
    const merged = (at: string, lastColumn: string, width: number) => {
      const number = createNumber(undefined, {
        box: box.construct(xy.ZERO, { width, height: size.height }),
        location: { x: "right", y: "center" },
      });
      const { type, state } = cellChild(at, {});
      return {
        [at]: {
          type,
          state: { ...state, lastRow: at[1], lastColumn },
          children: { [valueKey(at)]: number },
        },
      };
    };
    // The first clip is the one of the cell, when what stays in view covers a part. The
    // number then clips to its own box.
    const cutOf = ({ recorder }: ReturnType<typeof mount>): number | null => {
      const { calls } = recorder.upper2d;
      const at = calls.findIndex(({ op }) => op === "scissor");
      const isOfCell = at < calls.findIndex(({ op }) => op === "setTransform");
      return isOfCell ? box.left(calls[at].args[0] as box.Box) : null;
    };

    it("draws one while only its last column is in view", () => {
      const { draw, drawn } = mount(merged("A1", "B", 400), {
        scroll: { x: 70, y: 0 },
      });
      draw();
      expect(drawn()).toEqual([{ x: 30, y: 50 }]);
    });

    it("keeps one that starts in the frozen column at its place", () => {
      const scroll = { x: 400, y: 0 };
      const h = mount(merged("A1", "B", COLUMNS.A), { ...FROZEN, scroll });
      h.draw();
      expect(h.drawn()).toEqual([{ x: 120, y: 70 }]);
      expect(cutOf(h)).toBeNull();
    });

    it("cuts one that starts after the frozen column where it scrolls under it", () => {
      const scroll = { x: 40, y: 0 };
      const h = mount(merged("B1", "C", 400), { ...FROZEN, scroll });
      h.draw();
      expect(h.drawn()).toEqual([{ x: 140, y: 70 }]);
      expect(cutOf(h)).toBe(180);
    });
  });

  describe("clipping", () => {
    it("leaves the clip to the loop", () => {
      const { recorder, draw } = mount(["A1"]);
      draw();
      expect(recorder.scissorCalls).toEqual([]);
    });

    it("asks the loop to draw in the region while scrolled", () => {
      const { recorder, h } = mount(["A1"]);
      recorder.clear();
      h.setState((p) => ({ ...p, scroll: { x: 40, y: 120 } }));
      expect(recorder.loopCalls.at(-1)?.args[0].region).toEqual(REGION);
    });
  });

  describe("culling", () => {
    it.each([
      ["bottom", "A3"],
      ["right", "C1"],
    ])("skips a cell past the %s of the region", (_, past) => {
      const { draw, drawn } = mount(["A1", past]);
      draw();
      expect(drawn()).toEqual([{ x: 100, y: 50 }]);
    });

    it("lays out no cell past the edge of the region", () => {
      const { draw, valueOf } = mount(["A1", "A3"]);
      const [shown, past] = ["A1", "A3"].map((at) => vi.spyOn(valueOf(at), "layout"));
      draw();
      expect(shown).toHaveBeenCalled();
      expect(past).not.toHaveBeenCalled();
    });

    // The first read of a source starts its stream.
    it.each([
      ["starts the streams of a cell past the edge", true],
      ["starts no stream of a cell past the edge while hidden", false],
    ])("%s", (_, visible) => {
      const number = telemTest.source<number>(1);
      const text = telemTest.source<string>("Open");
      const reads = [vi.spyOn(number, "value"), vi.spyOn(text, "value")];
      const { component } = renderAether(table.Table, {
        state: { region: REGION, columns: lanes(COLUMNS), rows: lanes(ROWS), visible },
        render: canvasTest.record(),
        registry: { ...table.REGISTRY, ...value.REGISTRY, ...stringValue.REGISTRY },
        children: {
          A3: cellChild("A3", { number: createNumber(number), text: createText(text) }),
        },
      });
      component.render();
      expect(reads.map(({ mock }) => mock.calls.length > 0)).toEqual([
        visible,
        visible,
      ]);
    });

    it("draws a cell that only partly overlaps the region", () => {
      // The value centers its text, so the top 20 px of the cell hold it.
      const { draw, drawn } = mount(["A3"], { scroll: { x: 0, y: 20 } });
      draw();
      expect(drawn()).toEqual([{ x: 100, y: 330 }]);
    });

    it("draws a cell that the scroll brings into view", () => {
      const { h, draw, drawn } = mount(["A3"]);
      h.setState((p) => ({ ...p, scroll: { x: 0, y: 200 } }));
      draw();
      expect(drawn()).toEqual([{ x: 100, y: 150 }]);
    });

    it("skips a cell the offset takes out of view until it scrolls back", () => {
      const { h, draw, drawn } = mount(["A2"], { offset: { x: 0, y: 280 } });
      draw();
      expect(drawn()).toEqual([]);
      h.setState((p) => ({ ...p, scroll: { x: 0, y: 60 } }));
      draw();
      expect(drawn()).toEqual([{ x: 100, y: 300 }]);
    });

    it("skips a cell the scroll takes out of view", () => {
      const { h, draw, drawn } = mount(["A1", "A2"]);
      h.setState((p) => ({ ...p, scroll: { x: 0, y: 30 } }));
      draw();
      expect(drawn()).toEqual([{ x: 100, y: 50 }]);
    });
  });

  describe("text style", () => {
    it("shares the style of the first cell that has one", () => {
      const recorder = canvasTest.record();
      const h = renderAether(table.Table, {
        state: { region: REGION, columns: lanes(COLUMNS), rows: lanes(ROWS) },
        render: recorder,
        registry: { ...table.REGISTRY, ...value.REGISTRY, ...bandStrip.REGISTRY },
        children: {
          A1: cellChild("A1", {
            bar: {
              type: bandStrip.BandStrip.TYPE,
              state: {
                box: box.construct(0, 0, 60, 3),
                scale: { bands: [], smooth: false },
              },
            },
          }),
          B1: cellChild("B1", { number: createNumber() }),
        },
      });
      recorder.clear();
      h.component.render();
      const ops = recorder.upper2d.calls.map(({ op }) => op);
      expect(ops.indexOf("set:font")).toBeGreaterThanOrEqual(0);
      expect(ops.indexOf("set:font")).toBeLessThan(ops.indexOf("scissor"));
    });
  });

  describe("a cell of two parts", () => {
    const drawTwo = () => {
      const recorder = canvasTest.record();
      const h = renderAether(table.Table, {
        state: { region: REGION, columns: lanes(COLUMNS), rows: lanes(ROWS) },
        render: recorder,
        registry: { ...table.REGISTRY, ...value.REGISTRY },
        children: {
          A1: cellChild("A1", { first: createNumber(), second: createNumber() }),
        },
      });
      recorder.clear();
      h.component.render();
      const widthOf = (part: string) =>
        h.child<table.Cell>("A1").getChild<value.Value>(part)?.state.width;
      return { ops: recorder.upper2d.raw.calls.map(({ op }) => op), widthOf };
    };

    it("puts the canvas back between them", () => {
      const { ops } = drawTwo();
      const first = ops.indexOf("setTransform");
      const second = ops.lastIndexOf("setTransform");
      expect(second).toBeGreaterThan(first);
      expect(ops.slice(first, second)).toContain("restore");
    });

    it("lets each one act after the draw", () => {
      const { widthOf } = drawTwo();
      expect(widthOf("first")).toBeGreaterThan(0);
      expect(widthOf("second")).toBeGreaterThan(0);
    });
  });

  describe("hidden cells", () => {
    it("draws nothing for a hidden cell", () => {
      const { draw, drawn } = mount(["A1", "B1"], { hidden: ["A1"] });
      draw();
      expect(drawn()).toEqual([{ x: 160, y: 50 }]);
    });

    it("draws a cell again once it is no longer hidden", () => {
      const { h, draw, drawn } = mount(["A1", "B1"], { hidden: ["A1"] });
      h.setState((p) => ({ ...p, hidden: [] }));
      draw();
      expect(drawn()).toEqual([
        { x: 100, y: 50 },
        { x: 160, y: 50 },
      ]);
    });
  });

  describe("visibility", () => {
    it("draws no cells while hidden", () => {
      const { draw, drawn } = mount(["A1"], { visible: false });
      draw();
      expect(drawn()).toEqual([]);
    });

    it("leaves the canvas on becoming hidden", () => {
      const { recorder, h } = mount(["A1"]);
      recorder.clear();
      h.setState((p) => ({ ...p, visible: false }));
      expect(recorder.removeCalls).toEqual([`${table.Table.TYPE}-${h.component.key}`]);
    });

    it("leaves the canvas on delete", () => {
      const { recorder, h } = mount(["A1"]);
      recorder.clear();
      h.unmount();
      expect(recorder.removeCalls).toEqual([`${table.Table.TYPE}-${h.component.key}`]);
    });
  });

  describe("render requests", () => {
    it("requests a render when the state changes", () => {
      const { recorder, h } = mount(["A1"]);
      recorder.clear();
      h.setState((p) => ({ ...p, scroll: { x: 0, y: 10 } }));
      expect(recorder.loopCalls).toHaveLength(1);
    });

    it("asks the loop to clear its region on the canvas that cells draw on", () => {
      const { recorder, h } = mount(["A1"], { clearOverScan: 5 });
      recorder.clear();
      h.setState((p) => ({ ...p, scroll: { x: 0, y: 10 } }));
      expect(recorder.loopCalls[0].args[0]).toMatchObject({
        region: REGION,
        overscan: { x: 5, y: 5 },
        canvases: ["upper2d"],
      });
    });

    it("requests no render while hidden", () => {
      const { recorder, h } = mount(["A1"]);
      recorder.clear();
      h.setState((p) => ({ ...p, visible: false }));
      h.setState((p) => ({ ...p, scroll: { x: 0, y: 10 } }));
      expect(recorder.loopCalls).toHaveLength(0);
    });
  });

  it("draws a text cell", () => {
    const recorder = canvasTest.record();
    const h = renderAether(table.Table, {
      state: { region: REGION, columns: lanes(COLUMNS), rows: lanes(ROWS) },
      render: recorder,
      registry: { ...table.REGISTRY, ...stringValue.REGISTRY },
      children: {
        A1: cellChild("A1", {
          text: createText(telemTest.source<string>("Open")),
        }),
      },
    });
    recorder.clear();
    h.component.render();
    const drawn = recorder.upper2d.calls.filter(({ op }) => op === "fillText");
    expect(drawn.map(({ args }) => args[0])).toEqual(["Open"]);
  });

  describe("cell failures", () => {
    const failFirst = () => {
      const m = mount(["A1", "B1"]);
      vi.spyOn(m.valueOf("A1"), "draw").mockImplementation(() => {
        throw new Error("cell blew up");
      });
      m.draw();
      return m;
    };

    it("reports a failing cell instead of throwing", () => {
      const { h } = failFirst();
      expect(h.providers.status?.state.statuses.at(-1)?.message).toEqual(
        "Failed to render table",
      );
    });

    it("draws the cells after a failing cell", () => {
      const { drawn } = failFirst();
      expect(drawn()).toEqual([{ x: 160, y: 50 }]);
    });
  });

  describe("a cell that loses its value", () => {
    const eraseFirst = () => {
      const m = mount(["A1", "B1"]);
      m.draw();
      m.recorder.clear();
      m.h.deleteChild("A1", valueKey("A1"));
      return m;
    };

    it("asks to clear only where the value was", () => {
      const { recorder } = eraseFirst();
      const damage = recorder.loopCalls.at(-1)?.args[0].damage?.() ?? [];
      const at = (x: number) => box.construct({ x, y: 50 }, size);
      expect(damage).toHaveLength(1);
      expect(box.areaIsZero(box.intersection(damage[0], at(100)))).toBe(false);
      expect(box.right(damage[0])).toBeLessThan(box.right(at(100)));
    });

    it("draws the value no more", () => {
      const { draw, drawn } = eraseFirst();
      draw();
      expect(drawn()).toEqual([{ x: 160, y: 50 }]);
    });
  });

  describe("texts", () => {
    /** Mounts a table with one part in each cell, and gives the texts of cells. */
    const textsOf = (parts: Record<string, MountChild>, cells: string[]) => {
      const { component } = renderAether(table.Table, {
        state: { region: REGION, columns: lanes(COLUMNS), rows: lanes(ROWS) },
        render: canvasTest.record(),
        registry: {
          ...table.REGISTRY,
          ...value.REGISTRY,
          [stringValue.StringValue.TYPE]: stringValue.StringValue,
        },
        children: Object.fromEntries(
          Object.entries(parts).map(([at, part]) => [
            at,
            cellChild(at, { [valueKey(at)]: part }),
          ]),
        ),
      });
      return () => component.texts(cells);
    };

    it("gives the text of a number and of a channel of text", () => {
      const parts = {
        A1: createNumber(telemTest.source(12.5)),
        B1: createText(telemTest.source("Armed")),
      };
      expect(textsOf(parts, ["A1", "B1"])()).toEqual({ A1: "12.50", B1: "Armed" });
    });

    it("gives an exponent that another program reads as a number", () => {
      const number = createNumber(telemTest.source(12345), { notation: "scientific" });
      const { A1 } = textsOf({ A1: number }, ["A1"])();
      expect(Number(A1)).toBeCloseTo(12345, -2);
    });

    it("follows the last value", () => {
      const source = telemTest.source(1);
      const texts = textsOf({ A1: createNumber(source) }, ["A1"]);
      expect(texts()).toEqual({ A1: "1.00" });
      source.setValue(2);
      expect(texts()).toEqual({ A1: "2.00" });
    });

    it("gives only the cells that it is asked for, also one out of view", () => {
      const parts = { A1: createNumber(), C3: createNumber() };
      expect(textsOf(parts, ["C3"])()).toEqual({ C3: "1.00" });
    });

    it("gives null for a number and a text that still load", () => {
      const number = telemTest.source(NaN);
      const text = telemTest.source("");
      for (const source of [number, text]) source.status = LOADING_STATUS;
      const parts = { A1: createNumber(number), B1: createText(text) };
      const texts = textsOf(parts, ["A1", "B1"]);
      expect(texts()).toEqual({ A1: null, B1: null });
      number.setValue(3);
      text.setValue("Armed");
      expect(texts()).toEqual({ A1: "3.00", B1: "Armed" });
    });

    it("leaves out a cell that has no value yet, and one that is gone", () => {
      const parts = { A1: createNumber(telemTest.source(NaN)) };
      expect(textsOf(parts, ["A1", "gone"])()).toEqual({});
    });
  });

  it("asks for a render when a cell goes to another row", () => {
    const { h, recorder, draw, drawn } = mount(["A1"]);
    recorder.clear();
    h.setChildState("A1", table.Cell.TYPE, { column: "A", row: "2" });
    expect(recorder.loopCalls.at(-1)?.args[0]).toMatchObject({ reason: "layout" });
    draw();
    expect(drawn()).toEqual([{ x: 100, y: 80 }]);
  });
});
