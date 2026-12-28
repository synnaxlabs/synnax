// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";

import { describe, expect, it } from "vitest";

import { caseconv } from "@/caseconv";
import { curve } from "@/curve";

// The Core and the Driver give the same values. The canonical copy lives in
// x/testdata/curve.
const VALUES_URL = new URL("../../../testdata/curve/values.json", import.meta.url);

interface Case {
  name: string;
  curve: unknown;
  readings: (number | null)[];
  values: (number | null)[];
}

const cases = JSON.parse(readFileSync(VALUES_URL, "utf-8")) as Case[];

describe("evaluate", () => {
  it.each(cases)("should give the shared values of a $name", (c) => {
    const parsed = curve.curveZ.parse(caseconv.snakeToCamel(c.curve));
    expect(c.readings).toHaveLength(c.values.length);
    c.readings.forEach((reading, i) => {
      const value = curve.evaluate(parsed, reading ?? NaN);
      const want = c.values[i];
      if (want == null) expect(value, `reading ${i}`).toBeNaN();
      else expect(value, `reading ${i}`).toBeCloseTo(want, 9);
    });
  });
});
