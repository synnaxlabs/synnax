// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import {
  bandOf,
  clearOf,
  dragGap,
  dragPadding,
  scopeOf,
} from "@/schematic/spacing/spacing";

const { evenly } = Node.GroupBox;

const NONE = { altKey: false, shiftKey: false };
const ALT = { altKey: true, shiftKey: false };
const SHIFT = { altKey: false, shiftKey: true };
const BOTH = { altKey: true, shiftKey: true };

describe("scopeOf", () => {
  it.each([
    ["its own side", NONE, ["left"]],
    ["its own side with Shift", SHIFT, ["left"]],
    ["the side across too with Alt", ALT, ["left", "right"]],
    ["all four with Alt and Shift", BOTH, ["top", "right", "bottom", "left"]],
  ])("should set %s", (_, keys, sides) => {
    expect(scopeOf("left", keys)).toEqual(sides);
  });
});

describe("dragGap", () => {
  it("should follow the pointer", () => {
    expect(dragGap(10, 0, 7.4, NONE)).toBe(17);
  });

  it("should share the distance with each gap before the bar", () => {
    expect(dragGap(10, 2, 30, NONE)).toBe(20);
  });

  it("should go in steps of 10 with Shift", () => {
    expect(dragGap(12, 0, 9, SHIFT)).toBe(20);
  });

  it.each([
    [-50, 0],
    [500, 200],
  ])("should keep a drag by %d in its bounds", (by, gap) => {
    expect(dragGap(10, 0, by, NONE)).toBe(gap);
  });
});

describe("dragPadding", () => {
  it.each([
    ["left", -8],
    ["top", -8],
    ["right", 8],
    ["bottom", 8],
  ] as const)("should grow the %s side with its edge", (side, by) => {
    expect(dragPadding(evenly(16), side, by, NONE)).toEqual({
      ...evenly(16),
      [side]: 24,
    });
  });

  it("should give the side across the same value with Alt", () => {
    const start = { top: 1, right: 2, bottom: 3, left: 4 };
    expect(dragPadding(start, "right", 10, ALT)).toEqual({
      ...start,
      left: 12,
      right: 12,
    });
  });

  it("should give all four sides the same value with Alt and Shift", () => {
    const start = { top: 1, right: 2, bottom: 3, left: 4 };
    expect(dragPadding(start, "top", -10, BOTH)).toEqual(evenly(11));
  });

  it("should go in steps of 10 with Shift", () => {
    expect(dragPadding(evenly(16), "right", 9, SHIFT).right).toBe(30);
  });
});

describe("bandOf", () => {
  const frame = { box: box.construct({ x: 10, y: 20 }, { width: 200, height: 100 }) };

  it.each([
    ["left", { x: 10, y: 20 }, { width: 8, height: 100 }, 50],
    ["right", { x: 206, y: 20 }, { width: 4, height: 100 }, 50],
    ["top", { x: 10, y: 20 }, { width: 200, height: 2 }, 100],
    ["bottom", { x: 10, y: 114 }, { width: 200, height: 6 }, 100],
  ] as const)("should put the %s band inside the edge", (side, at, size, mid) => {
    const padding = { top: 2, right: 4, bottom: 6, left: 8 };
    expect(bandOf(side, { ...frame, gaps: [] }, padding)).toEqual({
      axis: side === "left" || side === "right" ? "x" : "y",
      box: box.construct(at, size),
      mid,
    });
  });

  it("should line its bar up with the bars of the gaps", () => {
    const gap = {
      axis: "x",
      index: 0,
      box: box.construct({ x: 80, y: 60 }, { width: 10, height: 50 }),
      mid: 15,
    } as const;
    const gaps = [gap];
    expect(bandOf("left", { ...frame, gaps }, evenly(8)).mid).toBe(55);
    expect(bandOf("top", { ...frame, gaps }, evenly(8)).mid).toBe(100);
  });
});

describe("clearOf", () => {
  const band = {
    axis: "x",
    box: box.construct({ x: 0, y: 100 }, { width: 0, height: 100 }),
    mid: 50,
  } as const;
  const REACH = { along: 20, across: 6 };
  const midOf = (...points: xy.XY[]): number => clearOf(band, points, REACH).mid;

  it("should leave a bar that covers no point", () => {
    expect(midOf()).toBe(50);
    expect(midOf({ x: 0, y: 170 }, { x: 6, y: 150 })).toBe(50);
  });

  it("should move a bar off a point by the shortest way", () => {
    expect(midOf({ x: 0, y: 150 })).toBe(30);
    expect(midOf({ x: 3, y: 145 })).toBe(65);
  });

  it("should clear each point near it", () => {
    expect(midOf({ x: 0, y: 150 }, { x: 0, y: 125 })).toBe(70);
  });

  it("should move a bar that goes up and down sideways", () => {
    const flat = {
      axis: "y",
      box: box.construct({ x: 100, y: 0 }, { width: 100, height: 0 }),
      mid: 50,
    } as const;
    expect(clearOf(flat, [{ x: 150, y: 0 }], REACH).mid).toBe(30);
  });
});
