// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Fill } from "@/table/fill";

// Four columns of 100 px and four rows of 40 px, with the second of each selected.
const SIZES = { x: [100, 100, 100, 100], y: [40, 40, 40, 40] };
const BLOCK = { start: { x: 1, y: 1 }, end: { x: 1, y: 1 } };

describe("how far a fill goes", () => {
  it.each([
    ["nowhere inside the block", { x: 150, y: 60 }, 0],
    ["nowhere just past the corner", { x: 205, y: 86 }, 0],
    ["to a row that the pointer is in", { x: 150, y: 100 }, 1],
    ["to the last row", { x: 150, y: 150 }, 2],
    ["to no new row at the edge of the table", { x: 150, y: 166 }, 2],
    ["to a new row past the end", { x: 150, y: 175 }, 3],
    ["to several new rows", { x: 150, y: 215 }, 4],
    ["up", { x: 150, y: 20 }, -1],
    ["up to the first row at most", { x: 150, y: -500 }, -1],
  ])("should go %s", (_, pointer, count) => {
    expect(Fill.extentAt(SIZES, BLOCK, pointer).count).toBe(count);
  });

  it.each([
    ["right", { x: 350, y: 100 }, 2],
    ["right into new columns", { x: 515, y: 100 }, 4],
    ["left", { x: 30, y: 60 }, -1],
  ])("should go %s when the pointer is further that way", (_, pointer, count) => {
    expect(Fill.extentAt(SIZES, BLOCK, pointer)).toEqual({ direction: "x", count });
  });

  it("should give new rows the sizes of the ones that they repeat", () => {
    const sizes = { x: [100], y: [40, 200] };
    const block = { start: { x: 0, y: 0 }, end: { x: 0, y: 1 } };
    const at = (y: number) => Fill.extentAt(sizes, block, { x: 50, y }).count;
    expect([240 + 45, 240 + 60, 240 + 240].map(at)).toEqual([1, 2, 2]);
  });

  it("should keep the cycle of the block in new rows past the rows below it", () => {
    // The block is the first two rows, so the first new row repeats the second.
    const sizes = { x: [100], y: [40, 200, 40] };
    const block = { start: { x: 0, y: 0 }, end: { x: 0, y: 1 } };
    const at = (y: number) => Fill.extentAt(sizes, block, { x: 50, y }).count;
    expect([280 + 60, 280 + 190, 280 + 210].map(at)).toEqual([2, 2, 3]);
  });

  it("should go nowhere when the block has no size", () => {
    const sizes = { x: [0], y: [0] };
    const block = { start: { x: 0, y: 0 }, end: { x: 0, y: 0 } };
    expect(Fill.extentAt(sizes, block, { x: 0, y: 90 }).count).toBe(0);
  });
});
