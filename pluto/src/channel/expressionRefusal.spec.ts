// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { expressionRefusal } from "@/channel/expressionRefusal";

describe("expressionRefusal", () => {
  it.each([
    [
      "an error with a position and a code",
      "1:16 error [E1000]: syntax error: extraneous input '*'",
      "Syntax error: extraneous input '*'",
    ],
    [
      "an error with a note",
      "1:17 error [E4004]: undefined symbol: tank\n  note: did you mean: tank_pt?",
      "Undefined symbol: tank. Did you mean: tank_pt?",
    ],
    [
      "a note with a position",
      "1:7 error: first\n  2:3 note: hint: change to `x`",
      "First. Hint: change to `x`",
    ],
    [
      "an error that starts with a name",
      "1:7 error: ctr0 is not a channel",
      "ctr0 is not a channel",
    ],
    ["an error with no position", "error: returns no value", "Returns no value"],
    [
      "the first of many errors",
      "1:7 error [E4004]: undefined symbol: a\n1:11 error [E4004]: undefined symbol: b",
      "Undefined symbol: a",
    ],
    [
      "an error after a warning",
      "1:0 warning: unused\n  note: remove it\n2:4 error: bad type",
      "Bad type",
    ],
  ])("should show %s as text", (_, message, expected) => {
    expect(expressionRefusal(message)).toBe(expected);
  });

  it("should return null for a message with no compile error", () => {
    expect(
      expressionRefusal("the calculations of a -> b -> a read each other"),
    ).toBeNull();
  });
});
