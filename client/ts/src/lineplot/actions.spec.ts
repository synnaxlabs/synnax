// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, TimeStamp } from "@synnaxlabs/x";
import { freeze } from "immer";
import { describe, expect, it } from "vitest";

import { actions } from "@/actions";
import { lineplot } from "@/lineplot";
import { query } from "@/query";
import type { ranger } from "@/ranger";
import type { text } from "@/text";

const PLOT = "11111111-2222-4333-8444-555555555555";

const createEmpty = (overrides: Partial<lineplot.LinePlot> = {}): lineplot.LinePlot =>
  lineplot.linePlotZ.parse({ name: "Test Line Plot", key: PLOT, ...overrides });

// lk is the key of the test plot's y1 line plotting yChannel against xChannel, or
// against time when xChannel is 0.
const lk = (yChannel: number, xChannel = 10): string =>
  lineplot.lineKey(
    PLOT,
    { yAxis: "y1", yChannel },
    xChannel === 0 ? undefined : xChannel,
  );

const TIME: lineplot.XAxisKind = { type: "time", mode: "absolute" };
const RELATIVE: lineplot.XAxisKind = { type: "time", mode: "relative" };
const VALUE: lineplot.XAxisKind = { type: "value" };

const apply = (
  state: lineplot.LinePlot,
  ...actions: lineplot.Action[]
): lineplot.LinePlot => lineplot.reduceAll(state, actions).next;

const roundTrip = (
  state: lineplot.LinePlot,
  ...actions: lineplot.Action[]
): lineplot.LinePlot => {
  const { next, inverse } = lineplot.reduceAll(state, actions);
  return lineplot.reduceAll(next, inverse).next;
};

const fixed = (hex: string): NonNullable<lineplot.Line["color"]> => ({
  type: "fixed",
  value: color.construct(hex),
});

const createLine = (key: string, hex: string): lineplot.Line =>
  lineplot.lineZ.parse({ key, color: fixed(hex), yAxis: "y1", yChannel: 1 });

const LARGE: text.Ref = { type: "fixed", size: 27, weight: 600 };

const setName = (name: string): lineplot.Action =>
  lineplot.set({ path: ["name"], value: name });

const keyRef = (k: string): ranger.Ref => ({ variant: "key", key: k });

const windowRef = (timeSpan: number): ranger.Ref => ({
  variant: "window",
  window: { variant: "dynamic", timeSpan },
});

const createRule = (key: string, label: string): lineplot.Rule =>
  lineplot.ruleZ.parse({
    key,
    label,
    color: fixed("#888888"),
    axis: "y1",
    position: 0,
  });

describe("lineplot reducer", () => {
  describe("set of the name", () => {
    it("should set the line plot name", () => {
      const out = apply(createEmpty({ name: "old" }), setName("new"));
      expect(out.name).toEqual("new");
    });
    it("should round-trip the previous name through its inverse", () => {
      const state = createEmpty({ name: "before" });
      expect(roundTrip(state, setName("after")).name).toEqual("before");
    });
    it("should target the name so concurrent sets of it invalidate each other", () => {
      const { targets } = lineplot.reduceAll(createEmpty(), [setName("x")]);
      expect(targets).toEqual(["name"]);
    });
  });

  describe("setTitleVisible", () => {
    it("should set title visibility, leaving the text style unchanged", () => {
      const out = apply(createEmpty(), lineplot.setTitleVisible({ visible: true }));
      expect(out.title.visible).toEqual(true);
      expect(out.title.textStyle).toEqual(createEmpty().title.textStyle);
    });
    it("should round-trip the previous visibility through its inverse", () => {
      const state = createEmpty();
      expect(
        roundTrip(state, lineplot.setTitleVisible({ visible: true })).title,
      ).toEqual(state.title);
    });
  });

  describe("setTitleStyle", () => {
    it("should set the text style, leaving visibility unchanged", () => {
      const out = apply(createEmpty(), lineplot.setTitleStyle({ textStyle: LARGE }));
      expect(out.title.textStyle).toEqual(LARGE);
      expect(out.title.visible).toEqual(createEmpty().title.visible);
    });
    it("should round-trip the previous text style through its inverse", () => {
      const state = createEmpty();
      expect(
        roundTrip(state, lineplot.setTitleStyle({ textStyle: LARGE })).title,
      ).toEqual(state.title);
    });
  });

  describe("setTitleColor", () => {
    it("should set the color", () => {
      const out = apply(
        createEmpty(),
        lineplot.setTitleColor({ textColor: fixed("#ff0000") }),
      );
      expect(out.title.textColor).toEqual(fixed("#ff0000"));
    });
    it("should round-trip a title with no color through its inverse", () => {
      const state = createEmpty();
      expect(
        roundTrip(state, lineplot.setTitleColor({ textColor: fixed("#ff0000") })).title
          .textColor,
      ).toBeUndefined();
    });
  });

  describe("setLegendHidden", () => {
    it("should set legend visibility, leaving position unchanged", () => {
      const out = apply(createEmpty(), lineplot.setLegendHidden({ hidden: true }));
      expect(out.legend.hidden).toEqual(true);
      expect(out.legend.position).toEqual(createEmpty().legend.position);
    });
    it("should round-trip the previous visibility through its inverse", () => {
      const state = createEmpty();
      expect(
        roundTrip(state, lineplot.setLegendHidden({ hidden: true })).legend,
      ).toEqual(state.legend);
    });
  });

  describe("setLegendPosition", () => {
    it("should set legend position, leaving visibility unchanged", () => {
      const out = apply(
        createEmpty(),
        lineplot.setLegendPosition({
          position: {
            x: 10,
            y: 20,
            root: { x: "left", y: "top" },
            units: { x: "px", y: "px" },
          },
        }),
      );
      expect(out.legend.position.x).toEqual(10);
      expect(out.legend.hidden).toEqual(createEmpty().legend.hidden);
    });
    it("should round-trip the previous position through its inverse", () => {
      const state = createEmpty();
      expect(
        roundTrip(
          state,
          lineplot.setLegendPosition({
            position: {
              x: 1,
              y: 2,
              root: { x: "left", y: "top" },
              units: { x: "px", y: "px" },
            },
          }),
        ).legend,
      ).toEqual(state.legend);
    });
  });

  describe("addChannel", () => {
    it("should append the channel to the named y-axis", () => {
      const out = apply(
        createEmpty(),
        lineplot.addChannel({ axisKey: "y1", channel: 42 }),
      );
      expect(out.channels.y1).toEqual([42]);
    });
    it("should be a no-op when the channel is already present", () => {
      const state = createEmpty({
        channels: { x1: undefined, y1: [42], y2: [], y3: [], y4: [] },
      });
      const out = apply(state, lineplot.addChannel({ axisKey: "y1", channel: 42 }));
      expect(out.channels.y1).toEqual([42]);
    });
    it("should round-trip through removeChannel as its inverse", () => {
      const state = createEmpty();
      expect(
        roundTrip(state, lineplot.addChannel({ axisKey: "y2", channel: 7 })).channels
          .y2,
      ).toEqual([]);
    });
    it("should target the channel so distinct channels do not invalidate each other", () => {
      const { targets } = lineplot.reduceAll(createEmpty(), [
        lineplot.addChannel({ axisKey: "y1", channel: 42 }),
      ]);
      expect(targets).toEqual(["channel:42"]);
    });
  });

  describe("removeChannel", () => {
    it("should drop the channel from the named y-axis", () => {
      const state = createEmpty({
        channels: { x1: undefined, y1: [1, 2, 3], y2: [], y3: [], y4: [] },
      });
      const out = apply(state, lineplot.removeChannel({ axisKey: "y1", channel: 2 }));
      expect(out.channels.y1).toEqual([1, 3]);
    });
    it("should be a no-op when the channel is not present", () => {
      const state = createEmpty({
        channels: { x1: undefined, y1: [1], y2: [], y3: [], y4: [] },
      });
      const out = apply(state, lineplot.removeChannel({ axisKey: "y1", channel: 99 }));
      expect(out.channels.y1).toEqual([1]);
    });
    it("should drop each copy of a channel bound twice, as the Core does", () => {
      const state = createEmpty({
        channels: { x1: undefined, y1: [1, 2, 2], y2: [], y3: [], y4: [] },
      });
      const out = apply(state, lineplot.removeChannel({ axisKey: "y1", channel: 2 }));
      expect(out.channels.y1).toEqual([1]);
      expect(out.lines.map((l) => l.yChannel)).toEqual([1]);
    });
    it("should round-trip through addChannel as its inverse", () => {
      const state = createEmpty({
        channels: { x1: undefined, y1: [5], y2: [], y3: [], y4: [] },
      });
      expect(
        roundTrip(state, lineplot.removeChannel({ axisKey: "y1", channel: 5 })).channels
          .y1,
      ).toEqual([5]);
    });
  });

  describe("setXChannel", () => {
    const manual = (state: lineplot.LinePlot): lineplot.LinePlot =>
      apply(
        state,
        lineplot.setAxisBounds({
          key: "x1",
          bounds: { lower: 10, upper: 20 },
          manualBounds: { lower: true, upper: true },
        }),
      );

    it("should set the x1 channel and kind", () => {
      const out = apply(
        createEmpty(),
        lineplot.setXChannel({ channel: 99, kind: VALUE }),
      );
      expect(out.channels.x1).toEqual(99);
      expect(out.axes.x1.kind).toEqual(VALUE);
    });

    it("should return the bounds to auto on a change of channel, and undo them", () => {
      const state = manual(
        apply(createEmpty(), lineplot.setXChannel({ channel: 42, kind: VALUE })),
      );
      const action = lineplot.setXChannel({ channel: 99, kind: VALUE });
      const out = apply(state, action).axes.x1;
      expect(out.bounds).toBeUndefined();
      expect(out.manualBounds).toEqual({ lower: false, upper: false });
      const restored = roundTrip(state, action);
      expect(restored.channels.x1).toEqual(42);
      expect(restored.axes.x1).toEqual(state.axes.x1);
    });

    it("should return the bounds to auto on a change of kind, and undo them", () => {
      const state = manual(createEmpty());
      const action = lineplot.setXChannel({ kind: RELATIVE });
      const out = apply(state, action).axes.x1;
      expect(out.kind).toEqual(RELATIVE);
      expect(out.bounds).toBeUndefined();
      expect(roundTrip(state, action).axes.x1).toEqual(state.axes.x1);
    });

    it("should keep the unit only while the axis plots values, and undo that", () => {
      const state = apply(
        createEmpty(),
        lineplot.setXChannel({ channel: 42, kind: VALUE }),
        lineplot.setAxisUnits({ key: "x1", units: "psi" }),
      );
      const other = lineplot.setXChannel({ channel: 99, kind: VALUE });
      expect(apply(state, other).axes.x1.units).toEqual("psi");
      const action = lineplot.setXChannel({ kind: TIME });
      expect(apply(state, action).axes.x1.units).toEqual("");
      expect(roundTrip(state, action).axes.x1).toEqual(state.axes.x1);
    });

    it("should drop a line with no y channel, and restore it on undo", () => {
      const stale = createLine("stale", "#ff0000");
      const state = createEmpty({ lines: [stale] });
      const action = lineplot.setXChannel({ channel: 99, kind: VALUE });
      expect(apply(state, action).lines).toEqual([]);
      expect(roundTrip(state, action).lines).toEqual([stale]);
    });

    it("should be a no-op for the same channel and kind", () => {
      const { targets } = lineplot.reduceAll(createEmpty(), [
        lineplot.setXChannel({ kind: TIME }),
      ]);
      expect(targets).toEqual([]);
    });

    it("should target the x-axis", () => {
      const { targets } = lineplot.reduceAll(createEmpty(), [
        lineplot.setXChannel({ channel: 99, kind: VALUE }),
      ]);
      expect(targets).toEqual(["axis:x1"]);
    });
  });

  describe("addRange and removeRange", () => {
    const r1 = "00000000-0000-4000-8000-000000000001";
    const r2 = "00000000-0000-4000-8000-000000000002";

    it("should append the range reference", () => {
      const out = apply(createEmpty(), lineplot.addRange({ range: keyRef(r1) }));
      expect(out.ranges).toEqual([keyRef(r1)]);
    });
    it("should drop the equal range reference", () => {
      const state = createEmpty({ ranges: [keyRef(r1), keyRef(r2)] });
      const out = apply(state, lineplot.removeRange({ range: keyRef(r1) }));
      expect(out.ranges).toEqual([keyRef(r2)]);
    });
    it("should round-trip add then remove via the captured inverses", () => {
      const state = createEmpty();
      expect(roundTrip(state, lineplot.addRange({ range: keyRef(r1) })).ranges).toEqual(
        [],
      );
    });
    it("should match a window by value", () => {
      const state = createEmpty({ ranges: [windowRef(60e9), windowRef(120e9)] });
      const out = apply(state, lineplot.removeRange({ range: windowRef(60e9) }));
      expect(out.ranges).toEqual([windowRef(120e9)]);
    });
    it("should target the range so distinct ranges do not invalidate each other", () => {
      const { targets } = lineplot.reduceAll(createEmpty(), [
        lineplot.addRange({ range: keyRef(r1) }),
      ]);
      expect(targets).toEqual([`range:${r1}`]);
    });
  });

  describe("range T0 and color", () => {
    const r1 = "00000000-0000-4000-8000-000000000001";
    const r2 = "00000000-0000-4000-8000-000000000002";
    const red = fixed("#FF0000");
    const t0 = new TimeStamp(5);
    const styled: ranger.Ref = { variant: "key", key: r1, t0, color: red };

    it("should color a range that a frozen action earlier in the batch adds", () => {
      const add = freeze(
        lineplot.addRange({ range: { variant: "key", key: r1, t0 } }),
        true,
      );
      const { next } = lineplot.reduceAll(createEmpty(), [
        add,
        lineplot.setRangeColor({ range: keyRef(r1), color: red }),
      ]);
      expect(next.ranges).toEqual([styled]);
      expect(next.ranges[0].variant === "key" && next.ranges[0].t0).toBeInstanceOf(
        TimeStamp,
      );
    });

    it("should not add a second reference to a range with another T0 or color", () => {
      const state = createEmpty({ ranges: [keyRef(r1)] });
      const { next, inverse } = lineplot.reduceAll(state, [
        lineplot.addRange({ range: styled }),
      ]);
      expect(next.ranges).toEqual([keyRef(r1)]);
      expect(inverse).toEqual([]);
    });

    it("should remove a reference whatever its T0 and color, and restore both on undo", () => {
      const state = createEmpty({ ranges: [styled] });
      const action = lineplot.removeRange({ range: keyRef(r1) });
      expect(apply(state, action).ranges).toEqual([]);
      expect(roundTrip(state, action).ranges).toEqual(state.ranges);
    });

    it("should keep the T0 and color of a range that setRanges keeps", () => {
      const state = createEmpty({ ranges: [styled] });
      const out = apply(
        state,
        lineplot.setRanges({ ranges: [keyRef(r1), keyRef(r2)] }),
      );
      expect(out.ranges).toEqual([state.ranges[0], keyRef(r2)]);
    });

    it("should set a new T0 and color on a range that setRanges keeps, and undo it", () => {
      const state = createEmpty({ ranges: [keyRef(r1), keyRef(r2)] });
      const action = lineplot.setRanges({ ranges: [styled, keyRef(r2)] });
      const { next, targets } = lineplot.reduceAll(state, [action]);
      expect(next.ranges).toEqual([styled, keyRef(r2)]);
      expect(targets).toEqual([`range:${r1}`]);
      expect(roundTrip(state, action).ranges).toEqual([keyRef(r2), keyRef(r1)]);
    });

    it("should set, reset, and round-trip the T0 of a saved range", () => {
      const state = createEmpty({ ranges: [keyRef(r1), keyRef(r2)] });
      const action = lineplot.setRangeT0({ range: r1, t0 });
      const out = apply(state, action);
      expect(out.ranges).toEqual([{ ...keyRef(r1), t0 }, keyRef(r2)]);
      expect(apply(out, lineplot.setRangeT0({ range: r1 })).ranges).toEqual(
        state.ranges,
      );
      expect(roundTrip(state, action).ranges).toEqual(state.ranges);
    });

    it("should not set the T0 of a range the plot does not show", () => {
      const { next, inverse } = lineplot.reduceAll(
        createEmpty({ ranges: [keyRef(r1)] }),
        [lineplot.setRangeT0({ range: r2, t0 })],
      );
      expect(next.ranges).toEqual([keyRef(r1)]);
      expect(inverse).toEqual([]);
    });

    it("should set and round-trip the color of a range", () => {
      const state = createEmpty({ ranges: [styled] });
      const blue = fixed("#0000FF");
      const action = lineplot.setRangeColor({ range: keyRef(r1), color: blue });
      expect(apply(state, action).ranges[0].color).toEqual(blue);
      expect(roundTrip(state, action).ranges).toEqual(state.ranges);
    });

    it.each([
      [
        "color",
        (k: string) => lineplot.setRangeColor({ range: keyRef(k), color: red }),
      ],
      ["T0", (k: string) => lineplot.setRangeT0({ range: k, t0 })],
    ])("should coalesce %s edits to one range, and not across ranges", (_, edit) => {
      const kind = (k: string): string => lineplot.kindOf([edit(k)]);
      expect(kind(r1)).toEqual(`range:${r1}`);
      expect(kind(r2)).not.toEqual(kind(r1));
    });
  });

  describe("kindOf", () => {
    it.each([
      ["label", (k: lineplot.AxisKey) => lineplot.setAxisLabel({ key: k, label: "a" })],
      [
        "label direction",
        (k: lineplot.AxisKey) =>
          lineplot.setAxisLabelDirection({ key: k, labelDirection: "y" }),
      ],
      [
        "label style",
        (k: lineplot.AxisKey) =>
          lineplot.setAxisLabelStyle({ key: k, labelStyle: LARGE }),
      ],
      [
        "label color",
        (k: lineplot.AxisKey) =>
          lineplot.setAxisLabelColor({ key: k, labelColor: fixed("#ff0000") }),
      ],
      [
        "bounds",
        (k: lineplot.AxisKey) =>
          lineplot.setAxisBounds({
            key: k,
            bounds: { lower: 0, upper: 1 },
            manualBounds: { lower: true, upper: true },
          }),
      ],
      [
        "units",
        (k: lineplot.AxisKey) => lineplot.setAxisUnits({ key: k, units: "bar" }),
      ],
      [
        "tick spacing",
        (k: lineplot.AxisKey) =>
          lineplot.setAxisTickSpacing({ key: k, tickSpacing: 60 }),
      ],
    ])("should coalesce %s edits to one axis, and not across axes", (_, edit) => {
      const kind = (k: lineplot.AxisKey): string => lineplot.kindOf([edit(k)]);
      expect(kind("x1")).toEqual("axis:x1");
      expect(kind("y1")).toEqual("axis:y1");
    });
  });

  describe("setChannels", () => {
    it("should replace the whole channel set on the named y-axis", () => {
      const state = createEmpty({
        channels: { x1: undefined, y1: [1, 2, 3], y2: [], y3: [], y4: [] },
      });
      const out = apply(
        state,
        lineplot.setChannels({ axisKey: "y1", channels: [2, 4] }),
      );
      expect(out.channels.y1).toEqual([2, 4]);
    });

    it("should be a no-op when the set is unchanged", () => {
      const state = createEmpty({
        channels: { x1: undefined, y1: [1, 2], y2: [], y3: [], y4: [] },
      });
      const { next, inverse, targets } = lineplot.reduceAll(state, [
        lineplot.setChannels({ axisKey: "y1", channels: [1, 2] }),
      ]);
      expect(next.channels.y1).toEqual([1, 2]);
      expect(inverse).toEqual([]);
      expect(targets).toEqual([]);
    });

    it("should reorder the channels and their lines as the Core does", () => {
      const state = apply(
        createEmpty({ channels: { x1: 10, y1: [], y2: [], y3: [], y4: [] } }),
        lineplot.setChannels({ axisKey: "y1", channels: [1, 2] }),
      );
      const { next, targets } = lineplot.reduceAll(state, [
        lineplot.setChannels({ axisKey: "y1", channels: [2, 1] }),
      ]);
      expect(next.channels.y1).toEqual([2, 1]);
      expect(next.lines.map((l) => l.key)).toEqual([lk(2), lk(1)]);
      expect(targets).toEqual(["channel:2", "channel:1", "order:y1"]);
    });

    it("should target a duplicate channel that is dropped", () => {
      const state = createEmpty({
        channels: { x1: undefined, y1: [1, 2, 2], y2: [], y3: [], y4: [] },
      });
      const { next, targets } = lineplot.reduceAll(state, [
        lineplot.setChannels({ axisKey: "y1", channels: [1, 2] }),
      ]);
      expect(next.channels.y1).toEqual([1, 2]);
      expect(targets).toEqual(["channel:2", "order:y1"]);
    });

    it("should restore the previous channel order through its inverse", () => {
      const state = createEmpty({
        channels: { x1: undefined, y1: [1, 2], y2: [], y3: [], y4: [] },
      });
      expect(
        roundTrip(state, lineplot.setChannels({ axisKey: "y1", channels: [2, 1] }))
          .channels.y1,
      ).toEqual([1, 2]);
    });

    it("should target the channels that changed and the order", () => {
      const state = createEmpty({
        channels: { x1: undefined, y1: [1, 2], y2: [], y3: [], y4: [] },
      });
      const { targets } = lineplot.reduceAll(state, [
        lineplot.setChannels({ axisKey: "y1", channels: [2, 3] }),
      ]);
      expect(targets).toEqual(["channel:1", "channel:3", "order:y1"]);
    });

    it("should round-trip the previous channel set through its inverse", () => {
      const state = createEmpty({
        channels: { x1: undefined, y1: [1, 2], y2: [], y3: [], y4: [] },
      });
      expect(
        roundTrip(state, lineplot.setChannels({ axisKey: "y1", channels: [3, 4] }))
          .channels.y1,
      ).toEqual([1, 2]);
    });

    it("should drop lines for removed channels and add lines for new ones", () => {
      const state = createEmpty({
        channels: { x1: 10, y1: [], y2: [], y3: [], y4: [] },
      });
      const withLines = apply(
        state,
        lineplot.setChannels({ axisKey: "y1", channels: [5] }),
      );
      const out = apply(
        withLines,
        lineplot.setChannels({ axisKey: "y1", channels: [6] }),
      );
      expect(out.lines.map((l) => l.key)).toEqual([lk(6, 10)]);
    });

    it("should preserve styling of surviving channels and restore dropped lines on undo", () => {
      const state = createEmpty({
        channels: { x1: 10, y1: [], y2: [], y3: [], y4: [] },
      });
      let s = apply(state, lineplot.setChannels({ axisKey: "y1", channels: [5, 6] }));
      const keep = lk(5, 10);
      const drop = lk(6, 10);
      s = apply(s, lineplot.setLineColor({ key: keep, color: fixed("#ff0000") }));
      s = apply(s, lineplot.setLineColor({ key: drop, color: fixed("#00ff00") }));
      const out = apply(s, lineplot.setChannels({ axisKey: "y1", channels: [5] }));
      const survivor = out.lines.find((l) => l.key === keep);
      expect(survivor?.color).toEqual(fixed("#ff0000"));
      const restored = roundTrip(
        s,
        lineplot.setChannels({ axisKey: "y1", channels: [5] }),
      );
      const dropped = restored.lines.find((l) => l.key === drop);
      expect(dropped?.color).toEqual(fixed("#00ff00"));
    });
  });

  describe("undo beside another writer", () => {
    const setup = (y1: number[]) => {
      const onError = (exc: Error) => {
        throw exc;
      };
      const docs = new query.Table<string, lineplot.LinePlot>({
        name: "line plots",
        onError,
      });
      const controller = new actions.Controller<
        string,
        lineplot.LinePlot,
        lineplot.Action
      >({
        store: docs,
        onError,
        onEpoch: () => () => {},
        onStreamDown: () => () => {},
        onMissed: () => () => {},
        applied: async () => {},
        reduce: lineplot.reduceAll,
        send: async () => [],
        kindOf: lineplot.kindOf,
        createOf: () => undefined,
      });
      docs.set(
        PLOT,
        createEmpty({ channels: { x1: undefined, y1, y2: [], y3: [], y4: [] } }),
      );
      return {
        controller,
        y1: () => docs.get(PLOT)?.channels.y1,
        edit: async (channels: number[]) =>
          await controller.dispatch(PLOT, [
            lineplot.setChannels({ axisKey: "y1", channels }),
          ]),
        remote: (action: lineplot.Action) =>
          controller.applyRemote(PLOT, 1, "remote", [action]),
      };
    };

    it.each([
      ["adds", lineplot.addChannel({ axisKey: "y1", channel: 5 }), [2, 1, 3, 4, 5]],
      ["removes", lineplot.removeChannel({ axisKey: "y1", channel: 4 }), [2, 1, 3]],
      [
        "sets",
        lineplot.setChannels({ axisKey: "y1", channels: [2, 1, 3, 5] }),
        [2, 1, 3, 5],
      ],
    ])(
      "should keep channels that another writer %s after a reorder",
      async (_, action, expected) => {
        const { controller, edit, remote, y1 } = setup([1, 2, 3, 4]);
        await edit([2, 1, 3, 4]);
        remote(action);
        await controller.undo(PLOT);
        expect(y1()).toEqual(expected);
      },
    );

    it.each([
      ["a membership change", [1, 2, 3, 4], [1, 2, 3, 4, 6]],
      ["a membership change with a reorder", [3, 1, 4], [3, 1, 4, 6]],
    ])(
      "should keep a channel that another writer adds after %s",
      async (_, channels, expected) => {
        const { controller, edit, remote, y1 } = setup([1, 2, 3]);
        await edit(channels);
        remote(lineplot.addChannel({ axisKey: "y1", channel: 6 }));
        await controller.undo(PLOT);
        expect(y1()).toEqual(expected);
      },
    );

    it("should undo a reorder when another writer changes another axis", async () => {
      const { controller, edit, remote, y1 } = setup([1, 2]);
      await edit([2, 1]);
      remote(lineplot.addChannel({ axisKey: "y2", channel: 5 }));
      await controller.undo(PLOT);
      expect(y1()).toEqual([1, 2]);
    });

    it("should still undo an added channel when another writer adds one", async () => {
      const { controller, remote, y1 } = setup([1]);
      await controller.dispatch(PLOT, [
        lineplot.addChannel({ axisKey: "y1", channel: 2 }),
      ]);
      remote(lineplot.addChannel({ axisKey: "y1", channel: 3 }));
      await controller.undo(PLOT);
      expect(y1()).toEqual([1, 3]);
    });
  });

  describe("setRanges", () => {
    const r1 = "00000000-0000-4000-8000-000000000001";
    const r2 = "00000000-0000-4000-8000-000000000002";
    const r3 = "00000000-0000-4000-8000-000000000003";

    it("should replace the whole range set", () => {
      const state = createEmpty({ ranges: [keyRef(r1), keyRef(r2)] });
      const out = apply(
        state,
        lineplot.setRanges({ ranges: [keyRef(r2), keyRef(r3)] }),
      );
      expect(out.ranges).toEqual([keyRef(r2), keyRef(r3)]);
    });

    it("should drop a reference to a range that an earlier one names", () => {
      const state = createEmpty({ ranges: [keyRef(r1)] });
      const { next, inverse } = lineplot.reduceAll(state, [
        lineplot.setRanges({ ranges: [keyRef(r2), keyRef(r1), keyRef(r2)] }),
      ]);
      expect(next.ranges).toEqual([keyRef(r2), keyRef(r1)]);
      expect(inverse).toEqual([lineplot.removeRange({ range: keyRef(r2) })]);
    });

    it("should be a no-op when the set is unchanged", () => {
      const state = createEmpty({ ranges: [keyRef(r1), keyRef(r2)] });
      const { next, inverse, targets } = lineplot.reduceAll(state, [
        lineplot.setRanges({ ranges: [keyRef(r1), keyRef(r2)] }),
      ]);
      expect(next.ranges).toEqual([keyRef(r1), keyRef(r2)]);
      expect(inverse).toEqual([]);
      expect(targets).toEqual([]);
    });

    it("should target only the ranges that changed", () => {
      const state = createEmpty({ ranges: [keyRef(r1), keyRef(r2)] });
      const { targets } = lineplot.reduceAll(state, [
        lineplot.setRanges({ ranges: [keyRef(r2), keyRef(r3)] }),
      ]);
      expect(targets).toEqual([`range:${r1}`, `range:${r3}`]);
    });

    it("should round-trip the previous range set through its inverse", () => {
      const state = createEmpty({ ranges: [keyRef(r1), keyRef(r2)] });
      expect(
        roundTrip(state, lineplot.setRanges({ ranges: [keyRef(r3)] })).ranges,
      ).toEqual([keyRef(r1), keyRef(r2)]);
    });

    it("should keep a range added after the edit when undone", () => {
      const state = createEmpty({ ranges: [keyRef(r1)] });
      const { next, inverse } = lineplot.reduceAll(state, [
        lineplot.setRanges({ ranges: [keyRef(r2)] }),
      ]);
      const concurrent = apply(next, lineplot.addRange({ range: keyRef(r3) }));
      expect(lineplot.reduceAll(concurrent, inverse).next.ranges).toEqual([
        keyRef(r3),
        keyRef(r1),
      ]);
    });

    it("should edit a window and leave the plot's lines unchanged", () => {
      const state = createEmpty({
        channels: { x1: 10, y1: [5], y2: [], y3: [], y4: [] },
      });
      let s = apply(state, lineplot.addChannel({ axisKey: "y1", channel: 5 }));
      s = apply(s, lineplot.addRange({ range: windowRef(60e9) }));
      const out = apply(s, lineplot.setRanges({ ranges: [windowRef(120e9)] }));
      expect(out.ranges).toEqual([windowRef(120e9)]);
      expect(out.lines).toEqual(s.lines);
    });

    it("should preserve int64 precision in a fixed window", () => {
      const fixed: ranger.Ref = {
        variant: "window",
        window: {
          variant: "static",
          timeRange: { start: "1788000000000000123", end: "1788000000000000456" },
        },
      };
      const out = apply(createEmpty(), lineplot.setRanges({ ranges: [fixed] }));
      expect(out.ranges).toEqual([fixed]);
    });
  });

  describe("relative time without a zero", () => {
    const r1 = "00000000-0000-4000-8000-000000000001";
    const fixedRef: ranger.Ref = {
      variant: "window",
      window: { variant: "static", timeRange: { start: "0", end: "1000" } },
    };

    // relativeOver returns a plot of the ranges with x1 in relative time and manual
    // bounds.
    const relativeOver = (ranges: ranger.Ref[]): lineplot.LinePlot =>
      apply(
        createEmpty({ ranges }),
        lineplot.setXChannel({ kind: RELATIVE }),
        lineplot.setAxisBounds({
          key: "x1",
          bounds: { lower: 0, upper: 60e9 },
          manualBounds: { lower: true, upper: true },
        }),
      );

    it("should give a saved range and a fixed window a zero, and a rolling window none", () => {
      expect(lineplot.hasZero(keyRef(r1))).toBe(true);
      expect(lineplot.hasZero(fixedRef)).toBe(true);
      expect(lineplot.hasZero(windowRef(60e9))).toBe(false);
    });

    it.each([
      ["removeRange", lineplot.removeRange({ range: keyRef(r1) })],
      ["setRanges", lineplot.setRanges({ ranges: [windowRef(60e9)] })],
    ])(
      "%s should return x1 to absolute time with auto bounds once no range has a zero",
      (_, action) => {
        const state = relativeOver([windowRef(60e9), keyRef(r1)]);
        const { next, inverse, targets } = lineplot.reduceAll(state, [action]);
        expect(next.axes.x1.kind).toEqual(TIME);
        expect(next.axes.x1.manualBounds).toEqual({ lower: false, upper: false });
        expect(targets).toContain("axis:x1");
        expect(lineplot.reduceAll(next, inverse).next).toEqual(state);
      },
    );

    it.each([
      ["swaps", [keyRef("00000000-0000-4000-8000-000000000002")]],
      ["recolors", [{ ...keyRef(r1), color: fixed("#ff0000") }]],
    ])(
      "should keep relative time when undoing a setRanges that %s the range with a zero",
      (_, ranges) => {
        const state = relativeOver([keyRef(r1)]);
        const action = lineplot.setRanges({ ranges });
        expect(lineplot.reduceAll(state, [action]).targets).toContain("axis:x1");
        expect(roundTrip(state, action)).toEqual(state);
      },
    );

    it("should keep relative time while a range with a zero remains", () => {
      const state = relativeOver([fixedRef, keyRef(r1)]);
      const out = apply(state, lineplot.removeRange({ range: keyRef(r1) }));
      expect(out.axes.x1).toEqual(state.axes.x1);
    });
  });

  describe("line creation", () => {
    const r1 = "00000000-0000-4000-8000-000000000001";
    const r2 = "00000000-0000-4000-8000-000000000002";

    it("should materialize one line per y-channel across every range", () => {
      const state = createEmpty({ ranges: [keyRef(r1), keyRef(r2)] });
      const s = apply(state, lineplot.setXChannel({ channel: 10, kind: VALUE }));
      const out = apply(s, lineplot.addChannel({ axisKey: "y1", channel: 5 }));
      expect(out.lines.map((l) => l.key)).toEqual([lk(5)]);
    });

    it("should give created lines the Oracle default styling", () => {
      const out = apply(
        createEmpty(),
        lineplot.addChannel({ axisKey: "y1", channel: 5 }),
      );
      expect(out.lines[0]).toMatchObject({
        yAxis: "y1",
        yChannel: 5,
        strokeWidth: 2,
        aggregation: "min_max",
        detail: "medium",
      });
    });

    it("should create a channel's line even when the plot has no ranges", () => {
      const out = apply(
        createEmpty(),
        lineplot.addChannel({ axisKey: "y1", channel: 5 }),
      );
      expect(out.lines).toHaveLength(1);
    });

    it("should leave lines unchanged when a range is added", () => {
      const state = apply(
        createEmpty(),
        lineplot.addChannel({ axisKey: "y1", channel: 5 }),
      );
      const out = apply(state, lineplot.addRange({ range: keyRef(r1) }));
      expect(out.lines).toEqual(state.lines);
    });

    it("should remove a channel's line when it is removed", () => {
      let s = apply(createEmpty(), lineplot.addChannel({ axisKey: "y1", channel: 5 }));
      s = apply(s, lineplot.addChannel({ axisKey: "y1", channel: 6 }));
      const out = apply(s, lineplot.removeChannel({ axisKey: "y1", channel: 5 }));
      expect(out.lines.map((l) => l.yChannel)).toEqual([6]);
    });

    it("should restore a removed line with its styling on undo", () => {
      let s = apply(createEmpty(), lineplot.addChannel({ axisKey: "y1", channel: 5 }));
      s = apply(
        s,
        lineplot.setLineColor({
          key: s.lines[0].key,
          color: fixed("#ff0000"),
        }),
      );
      const restored = roundTrip(
        s,
        lineplot.removeChannel({ axisKey: "y1", channel: 5 }),
      );
      expect(restored.lines).toHaveLength(1);
      expect(restored.lines[0].key).toEqual(lk(5, 0));
      expect(restored.lines[0].color).toEqual(fixed("#ff0000"));
    });

    it("should rekey a line when the x-channel changes", () => {
      const s = apply(
        createEmpty(),
        lineplot.addChannel({ axisKey: "y1", channel: 5 }),
      );
      const out = apply(s, lineplot.setXChannel({ channel: 20, kind: VALUE }));
      expect(out.lines.map((l) => l.key)).toEqual([lk(5, 20)]);
    });
  });

  describe("fine-grained axis actions", () => {
    it.each([
      {
        label: "setAxisLabel",
        action: lineplot.setAxisLabel({ key: "y1", label: "pressure" }),
        expected: { label: "pressure" },
      },
      {
        label: "setAxisLabelDirection",
        action: lineplot.setAxisLabelDirection({ key: "y1", labelDirection: "x" }),
        expected: { labelDirection: "x" },
      },
      {
        label: "setAxisLabelStyle",
        action: lineplot.setAxisLabelStyle({ key: "y1", labelStyle: LARGE }),
        expected: { labelStyle: LARGE },
      },
      {
        label: "setAxisLabelColor",
        action: lineplot.setAxisLabelColor({
          key: "y1",
          labelColor: fixed("#ff0000"),
        }),
        expected: { labelColor: fixed("#ff0000") },
      },
      {
        label: "setAxisUnits",
        action: lineplot.setAxisUnits({ key: "y1", units: "bar" }),
        expected: { units: "bar" },
      },
      {
        label: "setAxisTickSpacing",
        action: lineplot.setAxisTickSpacing({ key: "y1", tickSpacing: 50 }),
        expected: { tickSpacing: 50 },
      },
    ])("$label sets its field and round-trips via inverse", ({ action, expected }) => {
      const state = createEmpty();
      expect(apply(state, action).axes.y1).toMatchObject(expected);
      expect(roundTrip(state, action).axes.y1).toEqual(state.axes.y1);
    });

    it("setAxisBounds sets bounds and manual flags together and round-trips", () => {
      const state = createEmpty();
      const action = lineplot.setAxisBounds({
        key: "y1",
        bounds: { lower: 1, upper: 2 },
        manualBounds: { lower: true, upper: true },
      });
      const out = apply(state, action).axes.y1;
      expect(out.bounds).toEqual({ lower: 1, upper: 2 });
      expect(out.manualBounds).toEqual({ lower: true, upper: true });
      expect(roundTrip(state, action).axes.y1).toEqual(state.axes.y1);
    });

    it("targets the edited axis so distinct axes are independent", () => {
      const { targets } = lineplot.reduceAll(createEmpty(), [
        lineplot.setAxisLabel({ key: "y3", label: "x" }),
      ]);
      expect(targets).toEqual(["axis:y3"]);
    });
  });

  describe("fine-grained line actions", () => {
    const base = (): lineplot.LinePlot =>
      createEmpty({ lines: [createLine("l1", "#ff0000")] });
    it.each([
      {
        label: "setLineStrokeWidth",
        action: lineplot.setLineStrokeWidth({ key: "l1", strokeWidth: 5 }),
        expected: { strokeWidth: 5 },
      },
      {
        label: "setLineAggregation",
        action: lineplot.setLineAggregation({ key: "l1", aggregation: "average" }),
        expected: { aggregation: "average" },
      },
      {
        label: "setLineDetail",
        action: lineplot.setLineDetail({ key: "l1", detail: "high" }),
        expected: { detail: "high" },
      },
      {
        label: "setLineColor",
        action: lineplot.setLineColor({ key: "l1", color: fixed("#0000ff") }),
        expected: { color: fixed("#0000ff") },
      },
      {
        label: "setLineLabel",
        action: lineplot.setLineLabel({ key: "l1", label: "flow" }),
        expected: { label: "flow" },
      },
    ])("$label sets its field and round-trips via inverse", ({ action, expected }) => {
      const state = base();
      expect(apply(state, action).lines[0]).toMatchObject(expected);
      expect(roundTrip(state, action).lines[0]).toEqual(state.lines[0]);
    });

    it("clears a nullable field with null and round-trips", () => {
      const state = base();
      expect(
        apply(state, lineplot.setLineColor({ key: "l1" })).lines[0].color,
      ).toBeUndefined();
      expect(roundTrip(state, lineplot.setLineColor({ key: "l1" })).lines[0]).toEqual(
        state.lines[0],
      );
    });

    it("restores a previously-unset field on undo", () => {
      const start: lineplot.Line = {
        key: "l1",
        yAxis: "y1",
        yChannel: 1,
        strokeWidth: 2,
        aggregation: "min_max",
        detail: "medium",
      };
      const state = createEmpty({ lines: [start] });
      const action = lineplot.setLineColor({
        key: "l1",
        color: fixed("#ff0000"),
      });
      expect(apply(state, action).lines[0].color).toEqual(fixed("#ff0000"));
      expect(roundTrip(state, action).lines[0]).toEqual(state.lines[0]);
    });

    it("is a no-op when the line does not exist", () => {
      const { targets } = lineplot.reduceAll(createEmpty(), [
        lineplot.setLineColor({ key: "missing", color: fixed("#ff0000") }),
      ]);
      expect(targets).toEqual([]);
    });

    it("targets the line so distinct lines are independent", () => {
      const { targets } = lineplot.reduceAll(base(), [
        lineplot.setLineColor({ key: "l1", color: fixed("#0000ff") }),
      ]);
      expect(targets).toEqual(["line:l1"]);
    });
  });

  describe("setLine (full object)", () => {
    it("should replace an existing line's full configuration and round-trip", () => {
      const state = createEmpty({ lines: [createLine("l1", "#ff0000")] });
      const next: lineplot.Line = {
        key: "l1",
        yAxis: "y1",
        yChannel: 1,
        color: fixed("#0000ff"),
        strokeWidth: 4,
        aggregation: "average",
        detail: "high",
      };
      expect(apply(state, lineplot.setLine({ line: next })).lines[0]).toEqual(next);
      expect(roundTrip(state, lineplot.setLine({ line: next })).lines).toEqual(
        state.lines,
      );
    });
    it("should insert a new line and not record it as undoable", () => {
      const inserted: lineplot.Line = {
        key: "l1",
        yAxis: "y1",
        yChannel: 1,
        strokeWidth: 2,
        aggregation: "min_max",
        detail: "medium",
      };
      const { targets } = lineplot.reduceAll(createEmpty(), [
        lineplot.setLine({ line: inserted }),
      ]);
      expect(targets).toEqual([]);
      expect(apply(createEmpty(), lineplot.setLine({ line: inserted })).lines).toEqual([
        inserted,
      ]);
    });
  });

  describe("setRule and removeRule", () => {
    it("should append the rule when its key is new", () => {
      const out = apply(
        createEmpty(),
        lineplot.setRule({ rule: createRule("r1", "max") }),
      );
      expect(out.rules).toEqual([createRule("r1", "max")]);
    });
    it("should replace the rule in place when its key already exists", () => {
      const state = createEmpty({ rules: [createRule("r1", "max")] });
      const out = apply(state, lineplot.setRule({ rule: createRule("r1", "ceiling") }));
      expect(out.rules).toEqual([createRule("r1", "ceiling")]);
    });
    it("should drop the rule on removeRule", () => {
      const state = createEmpty({
        rules: [createRule("r1", "a"), createRule("r2", "b")],
      });
      const out = apply(state, lineplot.removeRule({ key: "r1" }));
      expect(out.rules).toEqual([createRule("r2", "b")]);
    });
    it("should round-trip add via the captured inverse removeRule", () => {
      const state = createEmpty();
      expect(
        roundTrip(state, lineplot.setRule({ rule: createRule("r1", "max") })).rules,
      ).toEqual([]);
    });
    it("should round-trip remove via the captured inverse setRule", () => {
      const state = createEmpty({ rules: [createRule("r1", "max")] });
      expect(roundTrip(state, lineplot.removeRule({ key: "r1" })).rules).toEqual(
        state.rules,
      );
    });
    it("should target the rule on both setRule and removeRule", () => {
      const state = createEmpty({ rules: [createRule("r1", "max")] });
      expect(
        lineplot.reduceAll(createEmpty(), [
          lineplot.setRule({ rule: createRule("r1", "max") }),
        ]).targets,
      ).toEqual(["rule:r1"]);
      expect(
        lineplot.reduceAll(state, [lineplot.removeRule({ key: "r1" })]).targets,
      ).toEqual(["rule:r1"]);
    });
  });

  describe("fine-grained rule actions", () => {
    const base = (): lineplot.LinePlot =>
      createEmpty({ rules: [createRule("r1", "max")] });
    it.each([
      {
        label: "setRuleLabel",
        action: lineplot.setRuleLabel({ key: "r1", label: "min" }),
        expected: { label: "min" },
      },
      {
        label: "setRuleColor",
        action: lineplot.setRuleColor({ key: "r1", color: fixed("#00ff00") }),
        expected: { color: fixed("#00ff00") },
      },
      {
        label: "setRuleAxis",
        action: lineplot.setRuleAxis({ key: "r1", axis: "y2" }),
        expected: { axis: "y2" },
      },
      {
        label: "setRuleLineWidth",
        action: lineplot.setRuleLineWidth({ key: "r1", lineWidth: 3 }),
        expected: { lineWidth: 3 },
      },
      {
        label: "setRuleLineDash",
        action: lineplot.setRuleLineDash({ key: "r1", lineDash: 4 }),
        expected: { lineDash: 4 },
      },
      {
        label: "setRuleUnits",
        action: lineplot.setRuleUnits({ key: "r1", units: "psi" }),
        expected: { units: "psi" },
      },
      {
        label: "setRulePosition",
        action: lineplot.setRulePosition({ key: "r1", position: 42 }),
        expected: { position: 42 },
      },
    ])("$label sets its field and round-trips via inverse", ({ action, expected }) => {
      const state = base();
      expect(apply(state, action).rules[0]).toMatchObject(expected);
      expect(roundTrip(state, action).rules[0]).toEqual(state.rules[0]);
    });

    it("is a no-op when the rule does not exist", () => {
      const { targets } = lineplot.reduceAll(createEmpty(), [
        lineplot.setRuleLabel({ key: "missing", label: "x" }),
      ]);
      expect(targets).toEqual([]);
    });

    it("targets the rule so distinct rules are independent", () => {
      const { targets } = lineplot.reduceAll(base(), [
        lineplot.setRuleLabel({ key: "r1", label: "x" }),
      ]);
      expect(targets).toEqual(["rule:r1"]);
    });
  });

  describe("lineplot.reduceAll", () => {
    it("should apply actions sequentially", () => {
      const out = apply(
        createEmpty({ name: "old" }),
        setName("renamed"),
        lineplot.addChannel({ axisKey: "y1", channel: 1 }),
        lineplot.addChannel({ axisKey: "y1", channel: 2 }),
      );
      expect(out.name).toEqual("renamed");
      expect(out.channels.y1).toEqual([1, 2]);
    });
    it("should collect inverses in reverse application order so undo replays them correctly", () => {
      const { inverse } = lineplot.reduceAll(createEmpty(), [
        setName("a"),
        setName("b"),
      ]);
      // first inverse popped is for the LAST action applied
      expect(inverse[0]).toEqual(setName("a"));
      expect(inverse[1]).toEqual(setName("Test Line Plot"));
    });
    it("should deduplicate targets", () => {
      const { targets } = lineplot.reduceAll(createEmpty(), [
        setName("a"),
        setName("b"),
      ]);
      expect(targets).toEqual(["name"]);
    });
    it("should union the distinct per-resource targets it touched", () => {
      const { targets } = lineplot.reduceAll(createEmpty(), [
        lineplot.addChannel({ axisKey: "y1", channel: 1 }),
        lineplot.addChannel({ axisKey: "y2", channel: 2 }),
        lineplot.setRule({ rule: createRule("r1", "max") }),
      ]);
      expect(new Set(targets)).toEqual(new Set(["channel:1", "channel:2", "rule:r1"]));
    });
  });
});

describe("actionZ wire format", () => {
  it("should reject an unknown action type", () => {
    expect(() => lineplot.actionZ.parse({ type: "bogus", bogus: {} })).toThrow();
  });
  it("should accept a known action with its payload field", () => {
    const parsed = lineplot.actionZ.parse({
      type: "set_title_visible",
      setTitleVisible: { visible: true },
    });
    expect(parsed.type).toEqual("set_title_visible");
  });
});

describe("scopedActionZ", () => {
  it("should parse a representative scoped action emitted by the server", () => {
    const parsed = lineplot.scopedActionZ.parse({
      key: "00000000-0000-4000-8000-000000000001",
      dispatchKey: "client-xyz",
      seq: 7,
      actions: [{ type: "set", set: { path: ["group"], value: "g" } }],
    });
    expect(parsed.dispatchKey).toEqual("client-xyz");
    expect(parsed.seq).toEqual(7);
    expect(parsed.actions).toHaveLength(1);
  });
  it("should default seq to 0 when absent", () => {
    const parsed = lineplot.scopedActionZ.parse({
      key: "00000000-0000-4000-8000-000000000001",
      dispatchKey: "client",
      actions: [],
    });
    expect(parsed.seq).toEqual(0);
  });
});

describe("group and project patches", () => {
  const G1 = "11111111-1111-4111-8111-111111111111";
  const G2 = "22222222-2222-4222-8222-222222222222";
  it.each(["group", "project"] as const)(
    "should clear the %s with a set of null, as the Core sends it",
    (field) => {
      const doc = createEmpty({ group: G1, project: G2 });
      const { next } = lineplot.reduceAll(doc, [
        lineplot.set({ path: [field], value: null }),
      ]);
      expect(next).not.toHaveProperty(field);
    },
  );
  it("should move the document into the group", () => {
    const doc = createEmpty();
    expect(
      lineplot.reduceAll(doc, [lineplot.set({ path: ["group"], value: G1 })]).next
        .group,
    ).toEqual(G1);
  });
  it("should move the document out of its group", () => {
    const doc = createEmpty({ group: G1 });
    expect(
      lineplot.reduceAll(doc, [lineplot.remove({ key: "group" })]).next.group,
    ).toBeUndefined();
  });
  it("should restore the previous group through its inverse", () => {
    const doc = createEmpty({ group: G1 });
    const { next, inverse } = lineplot.reduceAll(doc, [
      lineplot.set({ path: ["group"], value: G2 }),
    ]);
    expect(lineplot.reduceAll(next, inverse).next.group).toEqual(G1);
  });
  it("should move the document into the project", () => {
    const doc = createEmpty({ project: G1 });
    expect(
      lineplot.reduceAll(doc, [lineplot.set({ path: ["project"], value: G2 })]).next
        .project,
    ).toEqual(G2);
  });
});
