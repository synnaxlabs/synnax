// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import {
  type Drawn,
  ICON_ROOM,
  type Part,
  place,
  scaleIcon,
  scaleOf,
} from "@/schematic/control/placement";
import type { rect } from "@/schematic/rect";

const box = (left: number, top: number, width: number, height: number): rect.Rect => ({
  left,
  top,
  right: left + width,
  bottom: top + height,
});

const CLEAR: Drawn = { texts: [], shapes: [] };
// A valve of 40 by 40 at (100, 100), with its readout below it.
const VALVE: Part = {
  key: "valve",
  origin: { x: 100, y: 100 },
  body: box(100, 100, 40, 40),
};
const READOUT = box(90, 150, 60, 20);

const placeOne = (part: Part, drawn: Partial<Drawn> = {}, scale = 1) =>
  place([part], { ...CLEAR, ...drawn }, scale).get(part.key);

describe("schematic/control/placement", () => {
  it("should sit below a body with no readout, in the pixels of its node", () => {
    expect(placeOne(VALVE)).toEqual({ x: 10, y: 44 });
  });

  it("should take ICON_ROOM above a body whose other sides are not free", () => {
    const texts = [box(0, 100, 400, 300)];
    expect(placeOne(VALVE, { texts })).toEqual({ x: 10, y: -ICON_ROOM });
  });

  it("should sit to the right of the readout", () => {
    expect(placeOne({ ...VALVE, readout: READOUT })).toEqual({ x: 54, y: 50 });
  });

  it("should sit to the left of a readout that is left of the body", () => {
    const readout = box(30, 110, 60, 20);
    expect(placeOne({ ...VALVE, readout })).toEqual({ x: -94, y: 10 });
  });

  it("should take the other side of the readout when a line is in the way", () => {
    const shapes = [box(150, 0, 30, 400)];
    expect(placeOne({ ...VALVE, readout: READOUT }, { shapes })).toEqual({
      x: -34,
      y: 50,
    });
  });

  it("should cover a line before it covers a name", () => {
    // Only the place below is clear of the name. A line crosses it.
    const texts = [box(0, 0, 400, 139), box(0, 139, 105, 400), box(135, 139, 300, 400)];
    const shapes = [box(0, 140, 400, 60)];
    expect(placeOne(VALVE, { texts, shapes })).toEqual({ x: 10, y: 44 });
  });

  it("should ignore a panel that holds the whole part", () => {
    const shapes = [box(0, 0, 400, 400)];
    expect(placeOne(VALVE, { shapes })).toEqual({ x: 10, y: 44 });
  });

  it("should keep two icons apart", () => {
    const other: Part = { ...VALVE, key: "other" };
    const spots = place([VALVE, other], CLEAR, 1);
    expect(spots.get("other")).not.toEqual(spots.get("valve"));
  });

  it("should keep clear of an icon that stays, in any order of the parts", () => {
    const other: Part = { ...VALVE, key: "other" };
    const spot = { x: 10, y: 44 };
    const spots = place([VALVE, other], CLEAR, 1, new Map([["other", spot]]));
    expect(spots.get("other")).toEqual(spot);
    expect(spots.get("valve")).toEqual({ x: 10, y: -24 });
  });

  it("should give the same places each time", () => {
    const parts = [VALVE, { ...VALVE, key: "other", readout: READOUT }];
    expect(place(parts, CLEAR, 1)).toEqual(place(parts, CLEAR, 1));
  });

  it("should center a larger icon", () => {
    const scale = 1.8;
    expect(placeOne(VALVE, {}, scale)?.x).toBeCloseTo(20 - (20 * scale) / 2);
  });

  it.each([
    ["top", box(95, 90, 30, 30)],
    ["bottom", box(95, 100, 30, 30)],
    ["left", box(90, 95, 30, 30)],
    ["right", box(100, 95, 30, 30)],
  ] as const)("should grow an icon on the %s away from its body", (side, grown) => {
    expect(scaleIcon(box(100, 100, 20, 20), side, 1.5)).toEqual(grown);
  });

  it.each([
    [2, 1],
    [0.7, 1],
    [0.69, 1.3],
    [0.5, 1.3],
    [0.49, 1.8],
  ])("should scale an icon at a zoom of %d by %d", (zoom, scale) => {
    expect(scaleOf(zoom)).toEqual(scale);
  });
});
