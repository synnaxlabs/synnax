// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { bridges, type Run } from "@/schematic/edge/common/lines/crossings";

const horizontal = (key: string, width = 10, y = 50): Run => ({
  key,
  width,
  points: [
    { x: 0, y },
    { x: 100, y },
  ],
});

const vertical = (key: string, width = 10, x = 50): Run => ({
  key,
  width,
  points: [
    { x, y: 0 },
    { x, y: 100 },
  ],
});

describe("bridges", () => {
  it("should bridge the horizontal line over a vertical line as wide", () => {
    expect(bridges([vertical("v"), horizontal("h")])).toEqual(
      new Map([["h", [{ at: { x: 50, y: 50 }, under: 10, below: "v" }]]]),
    );
  });

  it("should bridge the wider line over the thinner", () => {
    expect(bridges([vertical("v", 14), horizontal("h", 8)])).toEqual(
      new Map([["v", [{ at: { x: 50, y: 50 }, under: 8, below: "h" }]]]),
    );
  });

  it("should not bridge a line that ends on another", () => {
    const tee: Run = {
      key: "tee",
      width: 10,
      points: [
        { x: 50, y: 50 },
        { x: 50, y: 100 },
      ],
    };
    expect(bridges([horizontal("h"), tee]).size).toBe(0);
  });

  it("should not bridge a line over itself", () => {
    const loop: Run = {
      key: "loop",
      width: 10,
      points: [
        { x: 0, y: 50 },
        { x: 100, y: 50 },
        { x: 100, y: 100 },
        { x: 50, y: 100 },
        { x: 50, y: 0 },
      ],
    };
    expect(bridges([loop]).size).toBe(0);
  });

  it("should bridge each crossing of a line", () => {
    expect(
      bridges([vertical("a", 10, 25), vertical("b", 10, 75), horizontal("h")]),
    ).toEqual(
      new Map([
        [
          "h",
          [
            { at: { x: 25, y: 50 }, under: 10, below: "a" },
            { at: { x: 75, y: 50 }, under: 10, below: "b" },
          ],
        ],
      ]),
    );
  });
});
