// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { type Column, sample } from "@/components/customers/signal";

const COLUMNS: Column[] = Array.from({ length: 4 }, (_, i) => ({
  center: (2 * i + 1) / 8,
  half: 1 / 8,
  gain: 1,
}));

const MIDDLE = 0.5;

// The highest point of the trace between two x positions.
const highest = (columns: Column[], from: number, to: number, depth = MIDDLE): number =>
  Math.max(
    ...Array.from({ length: 200 }, (_, i) =>
      sample(columns, from + ((to - from) * i) / 199, 0, depth),
    ),
  );

describe("sample", () => {
  it("should raise a peak in every column", () => {
    for (const { center, half } of COLUMNS)
      expect(highest(COLUMNS, center - half, center + half)).toBeGreaterThan(0.6);
  });

  it("should stay low between the columns", () => {
    for (const { center, half } of COLUMNS.slice(1))
      expect(sample(COLUMNS, center - half, 0, MIDDLE)).toBeLessThan(0.3);
  });

  it("should scale only the column whose gain changes", () => {
    const raised = COLUMNS.map((c, i) => (i === 1 ? { ...c, gain: 0 } : c));
    expect(highest(raised, 0.27, 0.48)).toBeLessThan(0.2);
    expect(highest(raised, 0.8, 0.95)).toBeCloseTo(highest(COLUMNS, 0.8, 0.95), 1);
  });

  it("should lift the middle traces above the front and back ones", () => {
    const middle = highest(COLUMNS, 0, 1);
    expect(highest(COLUMNS, 0, 1, 0)).toBeLessThan(middle);
    expect(highest(COLUMNS, 0, 1, 1)).toBeLessThan(middle);
  });

  it("should move with time", () => {
    expect(sample(COLUMNS, 0.125, 1, MIDDLE)).not.toBe(
      sample(COLUMNS, 0.125, 0, MIDDLE),
    );
  });
});
