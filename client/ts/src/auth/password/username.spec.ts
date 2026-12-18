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

import { password } from "@/auth/password";

describe("username", () => {
  const valid = (username: string) =>
    password.setUsernamePayloadZ.safeParse({ username }).success;

  it("should accept 64 characters with one outside the BMP", () => {
    expect(valid(`𠀀${"a".repeat(63)}`)).toBe(true);
  });

  it("should refuse 65 characters", () => {
    expect(valid("a".repeat(65))).toBe(false);
  });

  it("should refuse an empty username", () => {
    expect(valid("")).toBe(false);
  });

  // The Go and Python specs share these names, and Go checks them against the Core.
  const names = JSON.parse(
    readFileSync(
      new URL("../../../../../core/testdata/username/names.json", import.meta.url),
      "utf-8",
    ),
  ) as { accepted: string[]; refused: string[] };

  it.each(names.accepted)("should accept %j", (username) => {
    expect(valid(username)).toBe(true);
  });

  it.each(names.refused)("should refuse %j", (username) => {
    expect(valid(username)).toBe(false);
  });
});
