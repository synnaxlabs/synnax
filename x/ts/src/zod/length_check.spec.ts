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

import { net } from "@/net";
import { zod } from "@/zod";

// A hostname of 254 characters whose labels are each short enough to be valid.
const LONG_HOST = `${`${"a".repeat(63)}.`.repeat(3)}${"a".repeat(62)}`;

const messages = (schema: z.ZodType, value: unknown) =>
  schema.safeParse(value).error?.issues.map(({ path, message }) => ({ path, message }));

describe("length check messages", () => {
  it("should report only that an empty required field is required", () => {
    const schema = z
      .string()
      .min(1, "Name is required")
      .check(zod.maxLength(2, { label: "Name", when: zod.filled }));
    expect(messages(schema, "")).toEqual([{ path: [], message: "Name is required" }]);
    expect(messages(schema, "abc")).toEqual([
      { path: [], message: "Name must be at most 2 characters long" },
    ]);
  });

  it("should name the nested host of an address in its messages", () => {
    expect(messages(net.addressZ, { host: "" })).toEqual([
      { path: ["host"], message: "Host is required" },
    ]);
    expect(messages(net.addressZ, { host: LONG_HOST })).toEqual([
      { path: ["host"], message: "Host must be at most 253 characters long" },
    ]);
  });

  it("should keep the message of a check with no label", () => {
    expect(messages(z.string().check(zod.minLength(3, {})), "ab")).toEqual([
      { path: [], message: "must be at least 3 characters long" },
    ]);
  });
});
