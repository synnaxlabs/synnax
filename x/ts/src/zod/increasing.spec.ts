// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";
import * as z from "zod";

import { zod } from "@/zod";

const pointZ = z.object({ x: z.number() });
type Point = z.infer<typeof pointZ>;

describe("increasing", () => {
  const points = pointZ.array().check(zod.increasing((p: Point) => p.x, "x"));
  const numbers = z
    .number()
    .array()
    .check(zod.increasing((n: number) => n));

  it("should accept strictly increasing items", () => {
    expect(points.safeParse([{ x: 1 }, { x: 2 }]).success).toBe(true);
    expect(numbers.safeParse([]).success).toBe(true);
  });

  it("should flag each item that does not increase at its index and key", () => {
    const result = points.safeParse([{ x: 1 }, { x: 1 }, { x: 3 }, { x: 0 }]);
    expect(result.error?.issues.map(({ path }) => path)).toEqual([
      [1, "x"],
      [3, "x"],
    ]);
  });

  it("should path an issue at the index when no key is given", () => {
    const result = numbers.safeParse([2, 1]);
    expect(
      result.error?.issues.map(({ path, message }) => ({ path, message })),
    ).toEqual([{ path: [1], message: "must be greater than the item before it" }]);
  });
});
