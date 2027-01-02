// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { ICD } from "@/platform/icd";

describe("nameOfTask", () => {
  it.each([
    ["a name", "Tank", "Tank"],
    ["a name with spaces at its ends", " Tank ", "Tank"],
    ["an empty name", "", "HTTP read"],
    ["a name of only spaces", "  ", "HTTP read"],
  ])("should name the ICD of a task with %s", (_, name, expected) => {
    expect(ICD.nameOfTask(name, "HTTP read")).toBe(expected);
  });
});
