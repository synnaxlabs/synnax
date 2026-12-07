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

  it("should leave a line alone when its end is off the junction", () => {
    const paths = new Map([["a", [at(0, 48), at(90, 48)]]]);
    const tee = junction("j", at(100, 50), [{ line: "a", first: false }]);
    expect(Route.join(paths, [tee])).toEqual(paths);
  });
});
