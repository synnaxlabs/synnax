// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, describe, expect, it, vi } from "vitest";

import { Pumps } from "@/schematic/node/pumps";

// Each host rounds an exact 1 or 0 the same, so nudge moves only the other values.
const nudge = (v: number): number => {
  if (Math.abs(v) >= 1 || v === 0) return v;
  const bits = new BigInt64Array(new Float64Array([v]).buffer);
  bits[0] += 1n;
  return new Float64Array(bits.buffer)[0];
};

// A new import of the module gets new pumps, so no draw comes from an earlier draw.
const drawAll = async (name: string): Promise<string> => {
  vi.resetModules();
  const { Pumps: fresh } = await import("@/schematic/node/pumps");
  return JSON.stringify(
    [1, 2].map((scale) => fresh.DEFINITIONS[name].draw!(undefined, scale)),
  );
};

describe("Pumps", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  // Math.sin and Math.cos can differ in their last bit from one host to the next.
  it.each(Object.keys(Pumps.DEFINITIONS))(
    "should draw %s the same when sine and cosine are one bit off",
    async (name) => {
      const exact = await drawAll(name);
      const [sin, cos] = [Math.sin, Math.cos];
      vi.spyOn(Math, "sin").mockImplementation((a) => nudge(sin(a)));
      vi.spyOn(Math, "cos").mockImplementation((a) => nudge(cos(a)));
      expect(await drawAll(name)).toEqual(exact);
    },
  );
});
