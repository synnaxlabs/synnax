// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Flow } from "@/schematic/flow";

const createTrack = (): Flow.Track => {
  const svg = "http://www.w3.org/2000/svg";
  const marks = document.createElementNS(svg, "g");
  marks.append(document.createElementNS(svg, "path"));
  return {
    marks,
    glow: document.createElementNS(svg, "path"),
    width: 7,
    pattern: Flow.BORE,
    total: 90,
    offset: 0,
  };
};
const sample = { fraction: 1, stale: false, glow: "changing" } as const;

describe("line motion", () => {
  it("should map signed rates to speed with a dead zone and a cap", () => {
    expect(Flow.speed(1)).toBe(66);
    expect(Flow.speed(-0.25)).toBe(-33);
    expect(Flow.speed(0.049)).toBe(0);
    expect(Flow.speed(-0.05)).toBeLessThan(0);
    expect(Flow.speed(2)).toBe(Flow.speed(1.5));
    expect(Flow.speed(NaN)).toBe(0);
  });
  it("should ease from motion to rest without a jump and release the loop", () => {
    const m = new Flow.Motion(),
      t = createTrack();
    const offset = () => Number(t.marks.getAttribute("stroke-dashoffset"));
    expect(m.update(t, sample, false)).toBe(true);
    m.step(0);
    const initial = offset();
    m.step(100);
    expect(initial - offset()).toBeCloseTo(6.6);
    const at = offset();
    expect(m.update(t, { ...sample, fraction: 0 }, false)).toBe(true);
    expect(offset()).toBe(at);
    expect(Number(t.glow.getAttribute("opacity"))).toBeGreaterThan(0);
    m.step(200);
    expect(at - offset()).toBeCloseTo(6.6 * Math.exp(-0.4));
    for (let i = 3; i < 30; i++) m.step(i * 100);
    expect(m.step(3000)).toBe(false);
    expect(t.marks.getAttribute("opacity")).toBe("0");
    expect(t.glow.getAttribute("opacity")).toBe("0");
  });
  it("should discard motion and glow when the line loses data", () => {
    const m = new Flow.Motion(),
      t = createTrack();
    m.update(t, sample, false);
    m.update(t, { ...sample, fraction: -1 }, false);
    m.reset();
    expect(m.step(100)).toBe(false);
    expect(m.update(t, { ...sample, fraction: 0 }, false)).toBe(false);
    expect(t.marks.getAttribute("opacity")).toBe("0");
    expect(t.glow.getAttribute("opacity")).toBe("0");
  });
  it("should freeze stale marks at 40% and respect reduced motion", () => {
    const m = new Flow.Motion(),
      t = createTrack();
    m.update(t, { ...sample, glow: "flowing" }, false);
    m.step(0);
    m.step(50);
    const before = t.marks.innerHTML;
    expect(Number(t.glow.getAttribute("opacity"))).toBeGreaterThan(0);
    expect(m.update(t, { ...sample, stale: true }, false)).toBe(false);
    expect(t.marks.getAttribute("opacity")).toBe("0.4");
    expect(t.glow.getAttribute("opacity")).toBe("0");
    expect(t.marks.innerHTML).toBe(before);
    expect(m.update(t, sample, true)).toBe(false);
    expect(t.marks.innerHTML).toBe(before);
  });
  it("should let the last packet arrive and then release the loop", () => {
    const m = new Flow.Motion(),
      t = { ...createTrack(), pattern: Flow.DATA };
    m.update(t, sample, false);
    m.step(0);
    m.step(100);
    expect(t.marks.firstElementChild?.getAttribute("stroke-dasharray")).toContain(
      "6.6",
    );
    expect(m.update(t, { ...sample, fraction: 0 }, false)).toBe(true);
    for (let i = 2; i < 16; i++) expect(m.step(i * 100)).toBe(true);
    expect(m.step(1600)).toBe(false);
  });
  it("should reverse vacuum chevrons and fit inside the smallest bore", () => {
    const t = {
      ...createTrack(),
      width: 3,
      vacuum: [
        { x: 0, y: 0 },
        { x: 100, y: 0 },
      ],
    };
    new Flow.Motion().update(t, { ...sample, fraction: -1 }, false);
    expect(t.marks.firstElementChild?.getAttribute("d")).toContain("L32.5,0");
  });
});
