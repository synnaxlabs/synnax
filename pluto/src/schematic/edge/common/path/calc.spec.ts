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

import { Path } from "@/schematic/edge/common/path";

const HORIZONTAL: xy.XY[] = [
  { x: 0, y: 50 },
  { x: 100, y: 50 },
];

describe("Path.rounded", () => {
  it("draws a straight segment", () => {
    expect(Path.rounded(HORIZONTAL)).toEqual("M0,50L100,50");
  });

  it("rounds corners with a quadratic curve", () => {
    expect(
      Path.rounded([
        { x: 0, y: 0 },
        { x: 100, y: 0 },
        { x: 100, y: 100 },
      ]),
    ).toEqual("M0,0L94,0Q100,0 100,6L100,100");
  });

  it("rounds corners with a larger radius", () => {
    expect(
      Path.rounded(
        [
          { x: 0, y: 0 },
          { x: 100, y: 0 },
          { x: 100, y: 100 },
        ],
        20,
      ),
    ).toEqual("M0,0L80,0Q100,0 100,20L100,100");
  });

  it("rounds less where a run is too short for the radius", () => {
    expect(
      Path.rounded(
        [
          { x: 0, y: 0 },
          { x: 10, y: 0 },
          { x: 10, y: 100 },
        ],
        20,
      ),
    ).toEqual("M0,0L5,0Q10,0 10,5L10,100");
  });

  it("moves each end inward by a positive trim and outward by a negative one", () => {
    expect(Path.rounded(HORIZONTAL, 6, [10, -5])).toEqual("M10,50L105,50");
  });

  it("keeps every corner where it was when it trims an end", () => {
    const bent = [
      { x: 0, y: 0 },
      { x: 100, y: 0 },
      { x: 100, y: 100 },
    ];
    expect(Path.rounded(bent, 6, [50, 0])).toEqual("M50,0L94,0Q100,0 100,6L100,100");
  });

  it("never trims an end past the curve of the nearest corner", () => {
    const bent = [
      { x: 0, y: 0 },
      { x: 100, y: 0 },
      { x: 100, y: 100 },
    ];
    expect(Path.rounded(bent, 6, [99, 0])).toEqual("M94,0L94,0Q100,0 100,6L100,100");
  });

  it("never trims the ends of a straight path past each other", () => {
    expect(Path.rounded(HORIZONTAL, 6, [80, 40])).toEqual("M60,50L60,50");
  });
});
