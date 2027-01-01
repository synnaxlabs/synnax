// Copyright 2027 Synnax Labs, Inc.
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

import type { Keepout } from "@/schematic/keepout";
import { Node } from "@/schematic/node";

const { drawnBox, inOrder, partIn, slotsOf, withMoving } = Node.GroupBox;

const layout = (input: z.input<typeof schematic.groupLayoutZ>): schematic.GroupLayout =>
  schematic.groupLayoutZ.parse(input);

const size = (width: number, height: number): dimensions.Dimensions => ({
  width,
  height,
});

// part is a body at the origin, and how far it draws past it.
const part = (
  width: number,
  height: number,
  reach: Partial<Keepout.Reach> = {},
): Node.GroupBox.Part => ({
  box: box.construct(xy.ZERO, { width, height }),
  reach: { above: 0, below: 0, left: 0, right: 0, ...reach },
});

const PARTS = [part(40, 30), part(60, 50), part(20, 10)];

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
  slotsOf(
    sizes.map((s) => part(s.width, s.height)),
    l,
  ).at.map((at, i) => ({
    key: "abcdefgh"[i],
    box: box.construct(at, sizes[i]),
  }));

describe("GroupBox.partIn", () => {
  it("should give the part with the body that draws in the box", () => {
    const drawn = part(40, 30, { above: 18, below: 4, left: 7, right: 9 });
    expect(partIn(drawnBox(drawn), drawn.box)).toEqual(drawn);
  });
});

describe("GroupBox.slotsOf", () => {
  it("should put the parts of a row side by side, the gap apart", () => {
    const { at, size } = slotsOf(PARTS, layout({ type: "row", gap: 10 }));
    expect(at).toEqual([xy.ZERO, { x: 50, y: 0 }, { x: 120, y: 0 }]);
    expect(size).toEqual({ width: 140, height: 50 });
  });

  it("should put the parts of a column one under the other", () => {
    const { at, size } = slotsOf(PARTS, layout({ type: "column", gap: 10 }));
    expect(at).toEqual([xy.ZERO, { x: 0, y: 40 }, { x: 0, y: 100 }]);
    expect(size).toEqual({ width: 60, height: 110 });
  });

  it("should make each column and line of a grid as large as its largest part", () => {
    const { at, size } = slotsOf(PARTS, layout({ type: "grid", gap: 10, columns: 2 }));
    expect(at).toEqual([xy.ZERO, { x: 50, y: 0 }, { x: 0, y: 60 }]);
    expect(size).toEqual({ width: 110, height: 70 });
  });

  it.each([
    ["row", "center", [10, 0, 20], "y"],
    ["row", "end", [20, 0, 40], "y"],
    ["column", "center", [10, 0, 20], "x"],
    ["column", "end", [20, 0, 40], "x"],
  ] as const)("should align a %s by its %s", (type, align, want, axis) => {
    const { at } = slotsOf(PARTS, layout({ type, gap: 10, align }));
    expect(at.map((p) => p[axis])).toEqual(want);
  });

  it("should keep a name that is wider than its part clear of the next part", () => {
    const named = [part(30, 20, { left: 12, right: 12 }), part(30, 20, { left: 18 })];
    const { at, size } = slotsOf(named, layout({ type: "row", gap: 10 }));
    // The names end at 54 and start at 64, so they are the gap apart.
    expect(at).toEqual([
      { x: 12, y: 0 },
      { x: 82, y: 0 },
    ]);
    expect(size).toEqual({ width: 112, height: 20 });
  });

  it.each([
    ["start", [18, 18, 18], 58],
    ["center", [8, 18, 13], 48],
    ["end", [0, 20, 10], 40],
  ] as const)(
    "should line up the bodies of a row by their %s",
    (align, tops, height) => {
      const parts = [part(40, 40), part(40, 20, { above: 18 }), part(40, 30)];
      const { at, size } = slotsOf(parts, layout({ type: "row", align }));
      expect(at.map((p) => p.y)).toEqual(tops);
      expect(size.height).toBe(height);
    },
  );

  it("should line up the bodies of a column and of a grid, not their names", () => {
    const parts = [part(40, 20), part(40, 20, { left: 30, right: 30 }), part(40, 20)];
    const lefts = (type: "column" | "grid"): number[] =>
      slotsOf(parts, layout({ type, columns: 1 })).at.map((p) => p.x);
    expect(lefts("column")).toEqual([30, 30, 30]);
    expect(lefts("grid")).toEqual([30, 30, 30]);
  });

  it("should put the middle of a gap at the middle of the first body", () => {
    const parts = [part(40, 20, { above: 30 }), part(40, 20)];
    const { gaps } = slotsOf(parts, layout({ type: "row" }));
    expect(gaps[0].mid).toBe(40);
  });

  it("should align the parts of a grid from top to bottom only", () => {
    const { at } = slotsOf(
      PARTS,
      layout({ type: "grid", gap: 10, columns: 2, align: "end" }),
    );
    expect(at).toEqual([
      { x: 0, y: 20 },
      { x: 50, y: 0 },
      { x: 0, y: 60 },
    ]);
  });

  it("should give the gaps between columns first, then those between lines", () => {
    const { gaps } = slotsOf(PARTS, layout({ type: "grid", gap: 10, columns: 2 }));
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

describe("GroupBox.drawnBox", () => {
  const body = box.construct({ x: 10, y: 20 }, { width: 40, height: 40 });

  it("should hold what the part draws past each side of its body", () => {
    const reach = { above: 18, below: 6, left: 5, right: 7 };
    expect(drawnBox({ box: body, reach })).toEqual(
      box.construct({ x: 5, y: 2 }, { width: 52, height: 64 }),
    );
  });

  it("should be the body before the canvas reads the part", () => {
    expect(drawnBox({ box: body })).toEqual(body);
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
