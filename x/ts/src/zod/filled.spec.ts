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

describe("filled", () => {
  it("should skip the other checks of an empty required string", () => {
    const schema = z
      .string()
      .min(1, "Host is required")
      .refine((v) => /^[a-z]+$/.test(v), {
        error: "must be lowercase",
        when: zod.filled,
      });
    expect(schema.safeParse("").error?.issues.map(({ message }) => message)).toEqual([
      "Host is required",
    ]);
    expect(schema.safeParse("A").error?.issues.map(({ message }) => message)).toEqual([
      "must be lowercase",
    ]);
  });

  it("should skip the other checks of a value that is not a string", () => {
    const schema = z
      .string()
      .min(1, "Host is required")
      .check(zod.maxLength(3, { when: zod.filled }));
    expect(schema.safeParse(undefined).error?.issues).toHaveLength(1);
  });

  it("should let a parent check run beside an empty required field", () => {
    const schema = z
      .array(z.object({ name: z.string().min(1, "Name is required") }))
      .refine((items) => items.length < 2, "too many");
    expect(
      schema
        .safeParse([{ name: "" }, { name: "a" }])
        .error?.issues.map(({ message }) => message),
    ).toEqual(["Name is required", "too many"]);
  });
});
