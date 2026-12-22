// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Flux } from "@/flux";

describe("refusalText", () => {
  it.each([
    ["localAddress", "must be an IP address", "Local address must be an IP address"],
    ["data_type", "must be unique", "Data type must be unique"],
    ["name", "'a b' has invalid characters", "Name 'a b' has invalid characters"],
    ["name", "a channel named x already exists", "A channel named x already exists"],
    ["name", "an index keeps its name", "An index keeps its name"],
    ["name", "the name is reserved", "The name is reserved"],
  ])("should show %s with %s", (field, message, expected) => {
    expect(Flux.refusalText(field, message)).toBe(expected);
  });
});
