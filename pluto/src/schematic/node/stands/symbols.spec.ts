// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import { handleOf, sizedOf, specOf } from "@/schematic/testutil";

describe("Test stands", () => {
  it("should keep the thruster's ports on the axis where a stored one had them", () => {
    const spec = specOf("thruster");
    const placed = Node.Custom.placeInFrame({ spec, frame: sizedOf("thruster").frame });
    if (placed == null) throw new Error("expected the thruster to spill over its box");
    const { frame, inset } = placed;
    const width = frame.width - inset.left - inset.right;
    const height = frame.height - inset.top - inset.bottom;
    const at = (key: string): { x: number; y: number } => {
      const { x, y } = handleOf(spec, key).position;
      return { x: inset.left + x * width, y: inset.top + y * height };
    };
    // The old thruster held its injector port at 3.125% of its width, on its axis.
    expect(Math.abs(at("1").x - 0.03125 * 64.8)).toBeLessThan(1.5);
    expect(at("1").y).toBeCloseTo(16.8, 6);
    expect(at("2").y).toBeCloseTo(16.8, 6);
  });
});
