// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { placeAt, type Segment, spotOf } from "@/feature/cluster/beside";

const SIZE = { width: 40, height: 14 };
const LEVEL: Segment = [
  { x: 0, y: 0 },
  { x: 600, y: 0 },
];

describe("placeAt", () => {
  it.each([
    ["right", LEVEL],
    ["left", [LEVEL[1], LEVEL[0]] satisfies Segment],
  ] as const)("should sit over a link that goes to the %s", (_, [a, b]) => {
    const { y } = placeAt([a, b], { along: 0.5, side: 1 }, SIZE);
    expect(y).toBeLessThan(-SIZE.height / 2);
  });
});

describe("spotOf", () => {
  const placeOf = (...args: Parameters<typeof spotOf>) =>
    placeAt(args[0], spotOf(...args), args[1]);

  it("should sit in the middle, over the link, when nothing is there", () => {
    expect(spotOf(LEVEL, SIZE, [...LEVEL], [])).toEqual({ along: 0.5, side: 1 });
  });

  it("should go under the link when a Core is over it", () => {
    expect(placeOf(LEVEL, SIZE, [{ x: 300, y: -120 }], []).y).toBeGreaterThan(0);
  });

  it("should stay over the link when a Core is only near a corner of the text", () => {
    // 114 px from the corner of the text, 2 more than the radius of a Core, and GAP.
    const core = { x: 300 + 20 + 87, y: -14 - 7 - 87 };
    expect(spotOf(LEVEL, SIZE, [core], [])).toEqual({ along: 0.5, side: 1 });
  });

  it("should not sit on a link that crosses in the middle", () => {
    const crossing: Segment = [
      { x: 300, y: -200 },
      { x: 300, y: 200 },
    ];
    const { x } = placeOf(LEVEL, SIZE, [], [crossing]);
    expect(Math.abs(x - 300)).toBeGreaterThan(SIZE.width / 2);
  });
});
