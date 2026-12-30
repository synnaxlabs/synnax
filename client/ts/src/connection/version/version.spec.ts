// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { version } from "@/connection/version";

describe("version", () => {
  describe("isCompatible", () => {
    it.each([
      ["the same version", "0.62.1", "0.62.1", true],
      ["another patch", "0.62.1", "0.62.4", true],
      ["a candidate of the same minor", "0.62.0-rc.1", "0.62.4", true],
      ["another minor", "0.62.1", "0.63.1", false],
      ["another major", "0.62.1", "1.62.1", false],
      ["a development build", "0.0.0", "0.63.1", true],
      ["a stamped development build", "0.0.0-abc1234", "0.63.1", true],
      ["a version that is not valid", "latest", "0.63.1", false],
    ])("should compare %s", (_, a, b, expected) => {
      expect(version.isCompatible(a, b)).toBe(expected);
      expect(version.isCompatible(b, a)).toBe(expected);
    });
  });

  describe("isNewer", () => {
    it.each([
      ["0.63.0", "0.62.1", true],
      ["0.62.1", "0.63.0", false],
      ["0.62.1", "0.62.1", false],
      ["0.62.1", "latest", true],
      ["latest", "0.62.1", false],
    ])("should compare %s with %s", (a, b, expected) => {
      expect(version.isNewer(a, b)).toBe(expected);
    });
  });
});
