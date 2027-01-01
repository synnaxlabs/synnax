// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { box, type dimensions, xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { Node } from "@/schematic/node";

const { inOrder, slotsOf, withMoving } = Node.GroupBox;

const layout = (input: z.input<typeof schematic.groupLayoutZ>): schematic.GroupLayout =>
  schematic.groupLayoutZ.parse(input);

const size = (width: number, height: number): dimensions.Dimensions => ({
  width,
  height,
});

const SIZES = [size(40, 30), size(60, 50), size(20, 10)];

const item = (key: string, x: number, y: number, width = 40, height = 40) => ({
  key,
  box: box.construct({ x, y }, { width, height }),
});

const keysOf = (items: Node.GroupBox.Item[]): string =>
  items.map((i) => i.key).join(" ");

// place puts items of the sizes in their slots, as a canvas holds them at rest.
const place = (
  sizes: dimensions.Dimensions[],
  l: schematic.GroupLayout,
): Node.GroupBox.Item[] =>
  slotsOf(sizes, l).at.map((at, i) => ({
    key: "abcdefgh"[i],
    box: box.construct(at, sizes[i]),
  }));

describe("GroupBox.slotsOf", () => {
  it("should put the parts of a row side by side, the gap apart", () => {
    const { at, size } = slotsOf(SIZES, layout({ type: "row", gap: 10 }));
    expect(at).toEqual([xy.ZERO, { x: 50, y: 0 }, { x: 120, y: 0 }]);
    expect(size).toEqual({ width: 140, height: 50 });
  });

  it("should put the parts of a column one under the other", () => {
    const { at, size } = slotsOf(SIZES, layout({ type: "column", gap: 10 }));
    expect(at).toEqual([xy.ZERO, { x: 0, y: 40 }, { x: 0, y: 100 }]);
    expect(size).toEqual({ width: 60, height: 110 });
  });

  it("should make each column and line of a grid as large as its largest part", () => {
    const { at, size } = slotsOf(SIZES, layout({ type: "grid", gap: 10, columns: 2 }));
    expect(at).toEqual([xy.ZERO, { x: 50, y: 0 }, { x: 0, y: 60 }]);
    expect(size).toEqual({ width: 110, height: 70 });
  });

  it.each([
    ["row", "center", [10, 0, 20], "y"],
    ["row", "end", [20, 0, 40], "y"],
    ["column", "center", [10, 0, 20], "x"],
    ["column", "end", [20, 0, 40], "x"],
  ] as const)("should align a %s by its %s", (type, align, want, axis) => {
    const { at } = slotsOf(SIZES, layout({ type, gap: 10, align }));
    expect(at.map((p) => p[axis])).toEqual(want);
  });

  it("should align the parts of a grid from top to bottom only", () => {
    const { at } = slotsOf(
      SIZES,
      layout({ type: "grid", gap: 10, columns: 2, align: "end" }),
    );
    expect(at).toEqual([
      { x: 0, y: 20 },
      { x: 50, y: 0 },
      { x: 0, y: 60 },
    ]);
  });

  it("should give the gaps between columns first, then those between lines", () => {
    const { gaps } = slotsOf(SIZES, layout({ type: "grid", gap: 10, columns: 2 }));
    expect(gaps).toEqual([
      {
        axis: "x",
        index: 0,
        box: box.construct({ x: 40, y: 0 }, { width: 10, height: 70 }),
        mid: 25,
      },
      {
        axis: "y",
        index: 0,
        box: box.construct({ x: 0, y: 50 }, { width: 110, height: 10 }),
        mid: 20,
      },
    ]);
  });

  it("should give no size and no gap to no parts", () => {
    expect(slotsOf([], layout({ type: "grid" }))).toEqual({
      at: [],
      gaps: [],
      size: { width: 0, height: 0 },
    });
  });
});

describe("GroupBox.inOrder", () => {
  it("should read loose parts line by line", () => {
    const items = [
      item("d", 100, 105),
      item("b", 90, 12),
      item("c", 0, 100),
      item("a", 0, 0),
    ];
    expect(keysOf(inOrder(items, null))).toEqual("a b c d");
  });

  it("should keep the order of a row when a part grows over the next", () => {
    const items = [item("a", 0, 0, 400), item("b", 52, 0), item("c", 104, 0)];
    expect(keysOf(inOrder(items.toReversed(), "row"))).toEqual("a b c");
  });

  it("should keep the order of a column when a part grows over the next", () => {
    const items = [item("a", 0, 0, 40, 400), item("b", 0, 52), item("c", 0, 104)];
    expect(keysOf(inOrder(items.toReversed(), "column"))).toEqual("a b c");
  });

  it.each(["start", "center", "end"] as const)(
    "should keep the order of a grid that aligns by its %s",
    (align) => {
      const sizes = [size(40, 100), size(40, 20), size(40, 20), size(40, 60)];
      const l = layout({ type: "grid", columns: 2, align });
      const items = place(sizes, l);
      expect(keysOf(inOrder(items.toReversed(), "grid"))).toEqual("a b c d");
      const grown = items.map((i) =>
        i.key === "b" ? { ...i, box: box.resize(i.box, size(40, 300)) } : i,
      );
      expect(keysOf(inOrder(grown.toReversed(), "grid"))).toEqual("a b c d");
      // A part that a person holds leaves its place empty.
      const rest = items.filter((i) => i.key !== "b");
      expect(keysOf(inOrder(rest.toReversed(), "grid"))).toEqual("a c d");
    },
  );
});

describe("GroupBox.withMoving", () => {
  const row = layout({ type: "row" });
  const items = [item("a", 0, 0), item("b", 52, 0), item("c", 104, 0)];

  it("should put a part at the place nearest to it", () => {
    const at = (x: number): string =>
      keysOf(withMoving([...items, item("m", x, 30)], (k) => k === "m", xy.ZERO, row));
    expect(at(-80)).toEqual("m a b c");
    expect(at(50)).toEqual("a m b c");
    expect(at(400)).toEqual("a b c m");
  });

  it("should keep the order of two parts that move together", () => {
    const moved = [item("n", 30, 10), item("m", -20, 10), ...items];
    const order = withMoving(moved, (k) => k === "m" || k === "n", xy.ZERO, row);
    expect(keysOf(order)).toEqual("m n a b c");
  });

  it("should measure from the top left of the layout", () => {
    const origin = { x: 1000, y: 0 };
    const order = withMoving(
      [
        ...items.map((i) => ({ ...i, box: box.translate(i.box, origin) })),
        item("m", 1400, 0),
      ],
      (k) => k === "m",
      origin,
      row,
    );
    expect(keysOf(order)).toEqual("a b c m");
  });

  it("should order the parts by their places when all of them move", () => {
    expect(
      keysOf(withMoving(items.toReversed(), () => true, { x: 500, y: 0 }, row)),
    ).toEqual("a b c");
  });
});
