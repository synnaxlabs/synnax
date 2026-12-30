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

const nameZ = zod.trimmed(z.string());
const labelZ = z.object({ name: nameZ.min(1), note: z.string() });

describe("zod.trimmed", () => {
  it("should not change what the schema accepts or returns", () => {
    expect(nameZ.parse(" Tank ")).toBe(" Tank ");
  });

  it.each<[string, z.ZodType, string]>([
    ["a min", labelZ, "name"],
    ["an optional", z.object({ name: nameZ.optional() }), "name"],
    ["a default", z.object({ name: nameZ.min(1).default("a") }), "name"],
    ["a partial", labelZ.partial(), "name"],
    ["a pick", labelZ.pick({ name: true }), "name"],
    ["an extend", labelZ.extend({ key: z.string() }), "name"],
    [
      "a nested path",
      z.object({ rows: z.object({ l: labelZ }).array() }),
      "rows.0.l.name",
    ],
  ])("should find the mark through %s", (_, schema, path) => {
    expect(zod.isTrimmed(zod.getFieldSchema(schema, path))).toBe(true);
  });

  it("should not find a mark on another field", () => {
    expect(zod.isTrimmed(zod.getFieldSchema(labelZ, "note"))).toBe(false);
  });
});
