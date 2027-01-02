// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { UnexpectedError } from "@/index";
import { util } from "@/util";

describe("requireFirst", () => {
  it("should return the first record", () => {
    const record = { key: "a" };
    expect(util.requireFirst("range", [record, { key: "b" }])).toBe(record);
  });

  it("should throw when there is no record", () => {
    expect(() => util.requireFirst("range", [])).toThrow(
      new UnexpectedError("Expected one range, but found none"),
    );
  });
});
