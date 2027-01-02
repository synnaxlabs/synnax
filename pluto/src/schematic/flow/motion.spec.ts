// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Flow } from "@/schematic/flow";

const createTrack = (): Flow.Track => {
  const svg = "http://www.w3.org/2000/svg";
  const marks = document.createElementNS(svg, "g");
  marks.append(document.createElementNS(svg, "path"));
  return {
    marks,
    width: 7,
    pattern: Flow.BORE,
    total: 90,
    offset: 0,
  };
};
const sample = { fraction: 1, stale: false };

describe("showsState", () => {
  it("should take a data type or its name", () => {
    expect(Flow.showsState(DataType.UINT8)).toBe(true);
    expect(Flow.showsState("boolean")).toBe(true);
    expect(Flow.showsState("float32")).toBe(false);
  });
});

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
    const offset = () =>
      Number(t.marks.firstElementChild?.getAttribute("stroke-dashoffset"));
    expect(m.update(t, sample, false)).toBe(true);
    m.step(0);
    const initial = offset();
    m.step(100);
    expect(initial - offset()).toBeCloseTo(6.6);
    const at = offset();
    expect(m.update(t, { ...sample, fraction: 0 }, false)).toBe(true);
    expect(offset()).toBe(at);
    m.step(200);
    expect(at - offset()).toBeCloseTo(6.6 * Math.exp(-0.4));
    for (let i = 3; i < 30; i++) m.step(i * 100);
    expect(m.step(3000)).toBe(false);
    expect(t.marks.getAttribute("opacity")).toBe("0");
  });
  it("should move each layer by itself, so none inherits a value that changes", () => {
    const t = createTrack();
    t.marks.append(t.marks.children[0].cloneNode());
    const m = new Flow.Motion();
    m.update(t, sample, false);
    m.step(0);
    m.step(100);
    expect(t.marks.hasAttribute("stroke-dashoffset")).toBe(false);
    const offsets = [...t.marks.children].map((l) =>
      l.getAttribute("stroke-dashoffset"),
    );
    expect(Number(offsets[0])).toBeLessThan(0);
    expect(offsets).toEqual([offsets[0], offsets[0]]);
  });
  it("should draw packets with no offset from the pattern before them", () => {
    const m = new Flow.Motion(),
      t = createTrack();
    m.update(t, sample, false);
    m.step(0);
    m.step(100);
    expect(t.marks.firstElementChild?.hasAttribute("stroke-dashoffset")).toBe(true);
    m.update({ ...t, pattern: Flow.DATA }, sample, false);
    expect(t.marks.firstElementChild?.hasAttribute("stroke-dashoffset")).toBe(false);
  });
  it("should discard motion when the line loses data", () => {
    const m = new Flow.Motion(),
      t = createTrack();
    m.update(t, sample, false);
    m.update(t, { ...sample, fraction: -1 }, false);
    m.reset();
    expect(m.step(100)).toBe(false);
    expect(m.update(t, { ...sample, fraction: 0 }, false)).toBe(false);
    expect(t.marks.getAttribute("opacity")).toBe("0");
  });
  it("should freeze stale marks at their opacity and respect reduced motion", () => {
    const m = new Flow.Motion(),
      t = createTrack();
    m.update(t, sample, false);
    m.step(0);
    m.step(50);
    const before = t.marks.innerHTML;
    const opacity = t.marks.getAttribute("opacity");
    expect(Number(opacity)).toBeGreaterThan(0);
    expect(m.update(t, { ...sample, stale: true }, false)).toBe(false);
    expect(t.marks.getAttribute("opacity")).toBe(opacity);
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

describe("line tint", () => {
  it.each([1, 2, 3])("should tint contents %d at 10%% at rest", (contents) => {
    expect(Flow.lineTint(contents, false)).toBe(Flow.TINT.rest);
  });

  it("should tint moving gas and two phase at their share of a liquid", () => {
    expect(Flow.lineTint(1, true)).toBeCloseTo(0.14);
    expect(Flow.lineTint(2, true)).toBe(Flow.TINT.moving);
    expect(Flow.lineTint(3, true)).toBeCloseTo(0.26);
  });

  it("should give an empty line no tint and an unknown contents value none", () => {
    expect(Flow.lineTint(0, true)).toBe(0);
    expect(Flow.lineTint(0, false)).toBe(0);
    expect(Flow.lineTint(7, false)).toBeUndefined();
  });
});

describe("tint fade", () => {
  const createGroup = (): SVGGElement =>
    document.createElementNS("http://www.w3.org/2000/svg", "g");
  const opacity = (el: Element): number => Number(el.getAttribute("opacity"));

  it("should take its first target at once", () => {
    const fade = new Flow.Fade(),
      el = createGroup();
    expect(fade.update(el, 0.1, false)).toBe(false);
    expect(el.getAttribute("opacity")).toBe("0.1");
  });

  it("should ease out to a new target over 250 ms and release the loop", () => {
    const fade = new Flow.Fade(),
      el = createGroup();
    fade.update(el, 0.1, false);
    expect(fade.update(el, 0.4, false)).toBe(true);
    expect(fade.step(1000)).toBe(true);
    expect(opacity(el)).toBeCloseTo(0.1);
    expect(fade.step(1125)).toBe(true);
    expect(opacity(el)).toBeCloseTo(0.1 + 0.3 * (1 - 0.5 ** 3));
    expect(fade.step(1250)).toBe(false);
    expect(el.getAttribute("opacity")).toBe("0.4");
  });

  it("should turn back from where it is when the target changes", () => {
    const fade = new Flow.Fade(),
      el = createGroup();
    fade.update(el, 0, false);
    fade.update(el, 0.4, false);
    fade.step(0);
    fade.step(125);
    const at = opacity(el);
    expect(fade.update(el, 0, false)).toBe(true);
    fade.step(200);
    expect(opacity(el)).toBeCloseTo(at);
    fade.step(450);
    expect(el.getAttribute("opacity")).toBe("0");
  });

  it("should snap under reduced motion and on a new element", () => {
    const fade = new Flow.Fade(),
      el = createGroup();
    fade.update(el, 0.1, false);
    expect(fade.update(el, 0.4, true)).toBe(false);
    expect(el.getAttribute("opacity")).toBe("0.4");
    const next = createGroup();
    expect(fade.update(next, 0, false)).toBe(false);
    expect(next.getAttribute("opacity")).toBe("0");
  });
});
