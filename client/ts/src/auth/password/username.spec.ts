// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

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

  it.each([
    ["a space", "ali ce"],
    ["a no-break space", "ali ce"],
    ["a tab", "alice\t"],
    ["a zero-width space", "ali​ce"],
    ["nothing", ""],
  ])("should refuse a username with %s", (_, username) => {
    expect(valid(username)).toBe(false);
  });
});
