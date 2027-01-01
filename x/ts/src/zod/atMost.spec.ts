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

const base = z.object({
  high: z.number().gt(0).max(1000).default(10),
  low: z.number().min(0).max(1000).default(5),
});

describe("atMost", () => {
  const schema = base.check(zod.atMost("low", "high", "Low must not pass high"));

  it("should add an issue to the low key when it is above the high key", () => {
    expect(schema.safeParse({ low: 3, high: 2 }).error?.issues).toEqual([
      expect.objectContaining({ path: ["low"], message: "Low must not pass high" }),
    ]);
  });

  it("should accept equal numbers", () => {
    expect(schema.safeParse({ low: 2, high: 2 }).success).toBe(true);
  });
});

describe("fitDefaults", () => {
  const schema = base.check(zod.fitDefaults("low", "high"));

  it.each([
    ["keep both defaults", {}, { low: 5, high: 10 }],
    ["lower the low default to the high number", { high: 2 }, { low: 2, high: 2 }],
    ["raise the high default to the low number", { low: 50 }, { low: 50, high: 50 }],
    ["keep a default that fits", { high: 100 }, { low: 5, high: 100 }],
    ["keep two given numbers", { low: 40, high: 2 }, { low: 40, high: 2 }],
  ])("should %s", (_, input, want) => {
    expect(schema.parse(input)).toEqual(want);
  });

  it("should pass a validation of two given numbers that break the rule", () => {
    expect(schema.validate({ low: 40, high: 2 })).toBe(true);
  });

  it("should leave the input as it is", () => {
    const input = { high: 2 };
    schema.parse(input);
    expect(input).toEqual({ high: 2 });
  });

  it("should fit the defaults of a schema that extends the object", () => {
    const child = schema.safeExtend({
      high: z.number().default(50),
      low: z.number().default(25),
      name: z.string().default(""),
    });
    expect(child.parse({})).toEqual({ low: 25, high: 50, name: "" });
    expect(child.parse({ high: 2 })).toEqual({ low: 2, high: 2, name: "" });
    expect(child.parse({ low: 80 })).toEqual({ low: 80, high: 80, name: "" });
  });

  it("should fit the defaults of a nested object", () => {
    expect(z.object({ rates: schema }).parse({ rates: { high: 2 } })).toEqual({
      rates: { low: 2, high: 2 },
    });
  });

  it("should fit the defaults in an async parse", async () => {
    await expect(schema.parseAsync({ high: 2 })).resolves.toEqual({ low: 2, high: 2 });
  });

  it("should give only the issue of a number out of its own bounds", () => {
    expect(schema.safeParse({ high: 0 }).error?.issues).toEqual([
      expect.objectContaining({ path: ["high"] }),
    ]);
  });
});
