// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { type direction, xy } from "@synnaxlabs/x";
import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { after } from "@/table/after";
import { Borders } from "@/table/borders";
import { useDrawn } from "@/table/drawn";
import { formatOf, setCellFillColor } from "@/table/format";
import { Frozen } from "@/table/frozen";
import { Merge } from "@/table/merge";
import { Move } from "@/table/move";

const LINE: table.Line = {
  style: "solid",
  width: 3,
  color: { type: "fixed", value: [255, 0, 0, 1] },
};
const BLOCK = ["a1", "b1", "a2", "b2"];
const PLAIN = table.tableZ.parse({
  key: "00000000-0000-4000-8000-000000000001",
  name: "t",
  columns: ["a", "b", "c", "d"].map((key) => ({ key, size: 60 })),
  rows: ["1", "2", "3", "4"].map((y) => ({
    key: y,
    size: 40,
    cells: ["a", "b", "c", "d"].map((x) => ({
      key: `${x}${y}`,
      merge: BLOCK.includes(`${x}${y}`) ? "title" : undefined,
      config: { variant: "text", value: `${x}${y}` === "a1" ? "Fuel" : "" },
    })),
  })),
});
const BOXED = after(
  PLAIN,
  Borders.set(PLAIN.rows, Merge.mergesOf(PLAIN), BLOCK, "outside", LINE),
);
// Only the first cell of the merged cell has the fill, as after a merge.
const FILLED = after(
  PLAIN,
  setCellFillColor("1", PLAIN.rows[0].cells[0], {
    type: "fixed",
    value: [255, 0, 0, 1],
  }),
);

type Moves = Partial<Record<direction.Direction, Move.Plan>>;

const strokesOf = (t: table.Table, { x, y }: Moves = {}): Borders.Strokes => {
  const sizes = {
    x: t.columns.map(({ size }) => size),
    y: t.rows.map(({ size }) => size),
  };
  const view = { width: 0, height: 0 };
  const place = { sizes, count: xy.ZERO, view, inset: 0 };
  const { result } = renderHook(() =>
    useDrawn({
      ...place,
      formats: formatOf(t),
      columns: t.columns.map(({ key }) => key),
      merges: Merge.mergesOf(t),
      frozen: Frozen.construct(place),
      scrolled: { x: false, y: false },
      scroll: { subscribe: () => () => {}, get: () => xy.ZERO },
      offset: xy.ZERO,
      gridlines: true,
      indicators: true,
      radius: 0,
      movedRows: y ?? null,
      movedColumns: x ?? null,
    }),
  );
  return result.current.strokes;
};

describe("useDrawn", () => {
  it.each<[string, direction.Direction, Pick<Move.Plan, "indices" | "to">]>([
    ["the first column of a merged cell in it", "x", { indices: [0], to: 1 }],
    ["the first column of a merged cell out of it", "x", { indices: [0], to: 3 }],
    ["a column into a merged cell", "x", { indices: [3], to: 1 }],
    ["the last row of a merged cell out of it", "y", { indices: [1], to: 3 }],
    ["a row that is in no merged cell", "y", { indices: [2], to: 3 }],
  ])("should draw the lines that a move leaves while it takes %s", (_, dir, move) => {
    for (const t of [BOXED, FILLED]) {
      const plan = { ...move, ...Move.landingOf(t, dir, move) };
      const actions = Merge.settle(t, Move.actionsOf(t, dir, plan));
      expect(strokesOf(t, { [dir]: plan })).toEqual(strokesOf(after(t, actions)));
    }
  });
});
