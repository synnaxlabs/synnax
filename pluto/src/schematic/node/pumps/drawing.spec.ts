// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, describe, expect, it, vi } from "vitest";

import { type KindName, sized } from "@/schematic/node/pumps/drawing";

const KINDS: KindName[] = [
  "centrifugal",
  "axial",
  "turbo",
  "vane",
  "liquidRing",
  "screw",
  "cavity",
  "diaphragm",
  "piston",
  "ejector",
];

// Each host rounds an exact 1 or 0 the same, so nudge moves only the other values.
const nudge = (v: number): number => {
  if (Math.abs(v) >= 1 || v === 0) return v;
  const bits = new BigInt64Array(new Float64Array([v]).buffer);
  bits[0] += 1n;
  return new Float64Array(bits.buffer)[0];
};

const drawAll = (kind: KindName): string =>
  JSON.stringify([1, 2].map((scale) => sized(kind, 64).draw(undefined, scale)));

describe("sized", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  // Math.sin and Math.cos can differ in their last bit from one host to the next.
  it.each(KINDS)(
    "should draw %s the same when sine and cosine are one bit off",
    (kind) => {
      const exact = drawAll(kind);
      const [sin, cos] = [Math.sin, Math.cos];
      vi.spyOn(Math, "sin").mockImplementation((a) => nudge(sin(a)));
      vi.spyOn(Math, "cos").mockImplementation((a) => nudge(cos(a)));
      expect(drawAll(kind)).toEqual(exact);
    },
  );
});
