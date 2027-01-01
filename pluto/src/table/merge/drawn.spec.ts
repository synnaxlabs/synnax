// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Merge } from "@/table/merge";

const COUNT = 20;
const SIZE = 10;

// A table of 20 rows and columns of 10 px, with one merged cell from start to end.
const placed = (
  start: xy.XY,
  end: xy.XY,
  frozen: xy.XY = xy.ZERO,
  mark: string = "a",
): Merge.Placed => {
  const marks = Array.from({ length: COUNT }, (_, y) =>
    Array.from({ length: COUNT }, (_, x) => ({
      key: `x${x}y${y}`,
      x,
      mark,
      isEmpty: x !== start.x || y !== start.y,
    })).filter(({ x }) => y >= start.y && y <= end.y && x >= start.x && x <= end.x),
  );
  const sizes = new Array<number>(COUNT).fill(SIZE);
  return {
    merges: Merge.construct(marks),
    sizes: { x: sizes, y: sizes },
    frozen: { count: frozen, size: xy.scale(frozen, SIZE) },
  };
};

// The cells from 10 to 14 on each axis.
const ZONE = box.construct({ x: 100, y: 100 }, { x: 150, y: 150 });

describe("holdersIn", () => {
  it.each<[string, xy.XY, xy.XY]>([
    ["starts before the zone", { x: 2, y: 3 }, { x: 10, y: 10 }],
    ["is larger than the zone", { x: 2, y: 3 }, { x: 18, y: 18 }],
    ["starts in the last cells of the zone", { x: 14, y: 14 }, { x: 18, y: 18 }],
  ])("should give the first cell of one that %s", (_, start, end) => {
    expect(Merge.holdersIn(ZONE, placed(start, end))).toEqual([start]);
  });

  it.each<[string, xy.XY, xy.XY]>([
    ["ends at the start of the zone", { x: 2, y: 3 }, { x: 9, y: 18 }],
    ["starts at the end of the zone", { x: 2, y: 15 }, { x: 18, y: 18 }],
  ])("should leave out one that %s", (_, start, end) => {
    expect(Merge.holdersIn(ZONE, placed(start, end))).toEqual([]);
  });

  it("should give one in the frozen rows by its columns only", () => {
    const frozen = { x: 0, y: 2 };
    const near = placed({ x: 2, y: 1 }, { x: 12, y: 1 }, frozen);
    expect(Merge.holdersIn(ZONE, near)).toEqual([{ x: 2, y: 1 }]);
    const far = placed({ x: 2, y: 1 }, { x: 5, y: 1 }, frozen);
    expect(Merge.holdersIn(ZONE, far)).toEqual([]);
  });

  it("should give the place before a move of one that lands in the zone", () => {
    const still = placed({ x: 2, y: 3 }, { x: 12, y: 3 });
    const landed = placed({ x: 2, y: 11 }, { x: 12, y: 11 });
    expect(Merge.holdersIn(ZONE, still)).toEqual([]);
    expect(Merge.holdersIn(ZONE, still, landed)).toEqual([{ x: 2, y: 3 }]);
    expect(Merge.holdersIn(ZONE, landed, still)).toEqual([{ x: 2, y: 11 }]);
  });
});
