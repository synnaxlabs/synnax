// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Route } from "@/schematic/edge/common/route";

const at = (x: number, y: number): xy.XY => ({ x, y });

const junction = (
  key: string,
  center: xy.XY,
  ends: Route.Junction["ends"],
): Route.Junction => ({ key, at: center, ends });

describe("Route.join", () => {
  it("should move a tee onto the stepped arms through it", () => {
    const paths = new Map([
      ["a", [at(0, 48), at(100, 48), at(100, 50)]],
      ["b", [at(100, 50), at(100, 48), at(200, 48)]],
      ["c", [at(100, 50), at(100, 150)]],
    ]);
    const tee = junction("j", at(100, 50), [
      { line: "a", first: false },
      { line: "b", first: true },
      { line: "c", first: true },
    ]);
    expect(Route.join(paths, [tee])).toEqual(
      new Map([
        ["a", [at(0, 48), at(100, 48)]],
        ["b", [at(100, 48), at(200, 48)]],
        ["c", [at(100, 48), at(100, 150)]],
      ]),
    );
  });

  it("should move a tee onto the stepped arm nearest it, whatever the line order", () => {
    const paths = new Map([
      ["a", [at(0, 56), at(100, 56), at(100, 50)]],
      ["b", [at(100, 50), at(100, 49), at(200, 49)]],
      ["c", [at(100, 50), at(100, 150)]],
    ]);
    const ends: Route.Junction["ends"] = [
      { line: "a", first: false },
      { line: "b", first: true },
      { line: "c", first: true },
    ];
    const want = new Map([
      ["a", [at(0, 56), at(100, 56), at(100, 49)]],
      ["b", [at(100, 49), at(200, 49)]],
      ["c", [at(100, 49), at(100, 150)]],
    ]);
    expect(Route.join(paths, [junction("j", at(100, 50), ends)])).toEqual(want);
    expect(Route.join(paths, [junction("j", at(100, 50), ends.toReversed())])).toEqual(
      want,
    );
  });

  it("should hold a tee on a straight arm over a stepped one", () => {
    const paths = new Map([
      ["a", [at(0, 50), at(100, 50)]],
      ["b", [at(100, 50), at(100, 48), at(200, 48)]],
      ["c", [at(100, 50), at(100, 150)]],
    ]);
    const tee = junction("j", at(100, 50), [
      { line: "a", first: false },
      { line: "b", first: true },
      { line: "c", first: true },
    ]);
    expect(Route.join(paths, [tee])).toEqual(paths);
  });

  it("should never let a passive line decide where a tee sits", () => {
    const paths = new Map([
      ["a", [at(0, 48), at(100, 48), at(100, 50)]],
      ["b", [at(100, 50), at(100, 52), at(200, 52)]],
      ["c", [at(100, 50), at(100, 150)]],
    ]);
    const tee = junction("j", at(100, 50), [
      { line: "a", first: false, passive: true },
      { line: "b", first: true },
      { line: "c", first: true },
    ]);
    const joined = Route.join(paths, [tee]);
    expect(joined.get("a")).toEqual([at(0, 48), at(100, 48), at(100, 52)]);
    expect(joined.get("b")).toEqual([at(100, 52), at(200, 52)]);
  });

  it("should let a line passive at one tee place its other tee", () => {
    const paths = new Map([
      ["s", [at(0, 48), at(100, 48), at(100, 50)]],
      ["u", [at(0, 48), at(0, 150)]],
      ["t", [at(100, 50), at(100, 150)]],
    ]);
    const junctions = [
      junction("j1", at(0, 48), [
        { line: "s", first: true, passive: true },
        { line: "u", first: true },
      ]),
      junction("j2", at(100, 50), [
        { line: "s", first: false },
        { line: "t", first: true },
      ]),
    ];
    const joined = Route.join(paths, junctions);
    expect(joined.get("s")).toEqual([at(0, 48), at(100, 48)]);
    expect(joined.get("t")).toEqual([at(100, 48), at(100, 150)]);
  });

  it("should move two junctions joined by a straight line together", () => {
    const paths = new Map([
      ["a", [at(0, 48), at(100, 48), at(100, 50)]],
      ["link", [at(100, 50), at(300, 50)]],
      ["b", [at(300, 50), at(300, 150)]],
    ]);
    const junctions = [
      junction("j1", at(100, 50), [
        { line: "a", first: false },
        { line: "link", first: true },
      ]),
      junction("j2", at(300, 50), [
        { line: "link", first: false },
        { line: "b", first: true },
      ]),
    ];
    expect(Route.join(paths, junctions)).toEqual(
      new Map([
        ["a", [at(0, 48), at(100, 48)]],
        ["link", [at(100, 48), at(300, 48)]],
        ["b", [at(300, 48), at(300, 150)]],
      ]),
    );
  });

  it("should align a chain of tees with the ports beyond a short step", () => {
    const paths = new Map([
      ["a", [at(96.5, 0), at(96.5, 60), at(100, 60)]],
      ["link", [at(100, 60), at(100, 130)]],
      ["step", [at(100, 130), at(96, 130), at(96, 210)]],
      ["b", [at(96, 210), at(96.5, 250)]],
      ["branch", [at(100, 130), at(20, 130)]],
    ]);
    const tees = [
      junction("first", at(100, 60), [
        { line: "a", first: false },
        { line: "link", first: true },
      ]),
      junction("second", at(100, 130), [
        { line: "link", first: false },
        { line: "step", first: true },
        { line: "branch", first: true },
      ]),
      junction("third", at(96, 210), [
        { line: "step", first: false },
        { line: "b", first: true },
      ]),
    ];
    const joined = Route.join(paths, tees);
    for (const key of ["a", "link", "step", "b"])
      expect(joined.get(key)?.map((p) => p.x)).toEqual([96.5, 96.5]);
    expect(joined.get("branch")).toEqual([at(96.5, 130), at(20, 130)]);
  });

  it.each([
    { x: 96.5, step: [] },
    { x: 93, step: [at(93, 120)] },
  ])("should keep an offset to $x clear of the branch at a tee", ({ x, step }) => {
    const paths = new Map([
      ["top", [at(100, 0), at(100, 50)]],
      ["link", [at(100, 50), at(96, 50), at(96, 120)]],
      ["bottom", [at(96, 120), ...step, at(x, 150)]],
      ["side", [at(96, 120), at(0, 120)]],
    ]);
    const tees = [
      junction("a", at(100, 50), [
        { line: "top", first: false },
        { line: "link", first: true },
      ]),
      junction("b", at(96, 120), [
        { line: "link", first: false },
        { line: "bottom", first: true },
        { line: "side", first: true },
      ]),
    ];
    const joined = Route.join(paths, tees);
    expect(joined.get("bottom")).toEqual([
      at(100, 120),
      at(100, 135),
      at(x, 135),
      at(x, 150),
    ]);
    expect(joined.get("side")).toEqual([at(100, 120), at(0, 120)]);
  });

  it("should not move fixed lines for a passive link between tees", () => {
    const paths = new Map([
      ["a", [at(100, 0), at(100, 50)]],
      ["link", [at(100, 50), at(96, 50), at(96, 120)]],
      ["b", [at(96, 120), at(96, 160)]],
    ]);
    const tees = [
      junction("first", at(100, 50), [
        { line: "a", first: false },
        { line: "link", first: true, passive: true },
      ]),
      junction("last", at(96, 120), [
        { line: "link", first: false, passive: true },
        { line: "b", first: true },
      ]),
    ];
    const joined = Route.join(paths, tees);
    expect(joined.get("a")).toEqual(paths.get("a"));
    expect(joined.get("b")).toEqual(paths.get("b"));
  });

  it("should not accumulate small offsets across a staircase of tees", () => {
    const paths = new Map([["top", [at(100, 0), at(100, 50)]]]);
    const tees: Route.Junction[] = [];
    for (let i = 0; i < 5; i++) {
      const x = 100 + i * 9,
        y = 50 + i * 60;
      const ends = [{ line: i === 0 ? "top" : String(i - 1), first: false }];
      if (i < 4) {
        paths.set(String(i), [at(x, y), at(x + 9, y), at(x + 9, y + 60)]);
        ends.push({ line: String(i), first: true });
      }
      tees.push(junction(String(i), at(x, y), ends));
    }
    expect(Route.join(paths, tees).get("3")?.at(-1)).toEqual(at(136, 290));
  });

  it("should leave a line alone when its end is off the junction", () => {
    const paths = new Map([["a", [at(0, 48), at(90, 48)]]]);
    const tee = junction("j", at(100, 50), [{ line: "a", first: false }]);
    expect(Route.join(paths, [tee])).toEqual(paths);
  });
});
