// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Part } from "@/schematic/node/common/part";
import { Nozzle } from "@/schematic/node/vessels/nozzle";

const TUBE = { width: 10, wall: 1.5 };

/** FILLET is the radius of the curve from a pipe wall to a vessel wall. */
const FILLET = 5;
const AT = { x: 50, y: 0 };

/** points reads the points of a path. */
const points = (d: string): Array<{ x: number; y: number }> =>
  [...d.matchAll(/(-?[\d.]+),(-?[\d.]+)/g)].map(([, x, y]) => ({
    x: Number(x),
    y: Number(y),
  }));

describe("Nozzle.opening", () => {
  it("should curve each pipe wall into a straight vessel wall", () => {
    const { fillets } = Nozzle.opening(Nozzle.frame(AT, "top"), TUBE, 2);
    // Each curve leaves the middle of a pipe wall a fillet out of the vessel, and meets
    // the vessel wall a fillet past the pipe wall.
    expect(fillets).toBe("M45.75,-5Q45.75,0 40.75,0M54.25,-5Q54.25,0 59.25,0");
  });

  it("should cover the vessel wall across the pipe, past the inside of its stroke", () => {
    const { covers } = Nozzle.opening(Nozzle.frame(AT, "top"), TUBE, 2);
    expect(covers).toHaveLength(3);
    const ys = points(covers[0].d).map(({ y }) => y);
    expect(Math.max(...ys)).toBe(1.5);
    expect(Math.min(...ys)).toBe(-FILLET);
  });

  it("should turn with the side the pipe leaves from", () => {
    const { fillets } = Nozzle.opening(Nozzle.frame({ x: 0, y: 50 }, "left"), TUBE, 2);
    expect(fillets).toBe("M-5,45.75Q0,45.75 0,40.75M-5,54.25Q0,54.25 0,59.25");
  });

  it("should meet a curved wall where the wall sits", () => {
    const wall = (s: number): number => -0.1 * s * s;
    const { fillets } = Nozzle.opening(Nozzle.frame(AT, "top", wall), TUBE, 2);
    const ends = points(fillets).filter((_, i) => i % 3 === 2);
    for (const { x, y } of ends) expect(-y).toBeCloseTo(wall(x - AT.x), 1);
  });

  it("should keep a fillet short where the vessel wall falls away steeply", () => {
    const wall = (s: number): number => -3 * Math.abs(s);
    const { fillets } = Nozzle.opening(Nozzle.frame(AT, "top", wall), TUBE, 2);
    const [start, , end, otherStart, , otherEnd] = points(fillets);
    // Each arm of a curve is at most a fillet long.
    for (const [a, b] of [
      [start, end],
      [otherStart, otherEnd],
    ])
      expect(Math.hypot(a.x - b.x, a.y - b.y)).toBeLessThanOrEqual(2 * FILLET);
    expect(-end.y).toBeCloseTo(wall(end.x - AT.x), 1);
  });

  it("should end each fillet where the side of the vessel wall ends", () => {
    const frame = Nozzle.frame(AT, "top", () => 0, [6, Infinity]);
    const { fillets } = Nozzle.opening(frame, TUBE, 2);
    expect(fillets).toBe("M45.75,-1.75Q45.75,0 44,0M54.25,-5Q54.25,0 59.25,0");
  });

  it("should scale its sizes into the units of the drawing", () => {
    const { fillets } = Nozzle.opening(Nozzle.frame(AT, "top"), TUBE, 2, 2);
    expect(fillets).toBe("M47.88,-2.5Q47.88,0 45.38,0M52.13,-2.5Q52.13,0 54.63,0");
  });

  it("should open a jacketed pipe's way only across its inner tube's bore", () => {
    const jacketed = { width: 19, wall: 1.5, inner: 10 };
    const { covers } = Nozzle.opening(Nozzle.frame(AT, "top"), jacketed, 2);
    const xs = points(covers[0].d).map(({ x }) => x - AT.x);
    // The inner tube is 10 wide with walls of 1.5, so its bore spans 3.5 each side.
    expect(Math.max(...xs)).toBe(3.5);
    expect(Math.min(...xs)).toBe(-3.5);
  });

  it("should draw the flange every flange takes, clear of the curves", () => {
    const { flange } = Nozzle.opening(Nozzle.frame(AT, "top"), TUBE, 2, 1, true);
    // The curves end FILLET out of the wall, and the flange starts 2.5 past them.
    const { rings, seam } = Part.flange(FILLET + 2.5, TUBE.width / 2);
    const up: Part.Frame = {
      origin: AT,
      along: { x: 0, y: -1 },
      across: { x: 1, y: 0 },
    };
    expect(flange).toEqual({
      rings: Part.place(rings.join(""), up),
      seam: Part.place(seam, up),
    });
  });

  it("should scale a flange into the units of the drawing", () => {
    const { flange } = Nozzle.opening(Nozzle.frame(AT, "top"), TUBE, 2, 2, true);
    const { rings, seam } = Part.flange(FILLET + 2.5, TUBE.width / 2);
    const up: Part.Frame = {
      origin: AT,
      along: { x: 0, y: -0.5 },
      across: { x: 0.5, y: 0 },
    };
    expect(flange).toEqual({
      rings: Part.place(rings.join(""), up),
      seam: Part.place(seam, up),
    });
  });

  it.each([false, true])(
    "should start a pipe's look where the flange stands, flanged %s",
    (flanged) => {
      const { start } = Nozzle.opening(Nozzle.frame(AT, "top"), TUBE, 2, 1, flanged);
      expect(start).toBe(FILLET + 2.5);
    },
  );

  it("should start a pipe's look past the longer fillet on a curved wall", () => {
    const wall = (s: number): number => -0.1 * s * s;
    const { start, fillets } = Nozzle.opening(Nozzle.frame(AT, "top", wall), TUBE, 2);
    const out = Math.max(...points(fillets).map(({ y }) => -y));
    expect(start).toBeCloseTo(out + 2.5, 1);
  });

  it("should draw no flange on a nozzle that is not flanged", () => {
    const { flange } = Nozzle.opening(Nozzle.frame(AT, "top"), TUBE, 2);
    expect(flange).toBeUndefined();
  });
});
