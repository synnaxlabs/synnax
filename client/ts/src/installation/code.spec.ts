// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { ValidationError } from "@/errors";
import { installation } from "@/installation";

describe("installation.certificateCode", () => {
  // The Core makes the same codes, and its specs pin the same pairs.
  it.each([
    [
      "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
      "XJ4B-NP4P-AHH6-UQKB",
    ],
    ["0".repeat(64), "AAAA-AAAA-AAAA-AAAA"],
    ["f".repeat(64), "7777-7777-7777-7777"],
  ])("should make the code of %s", (fingerprint, code) => {
    expect(installation.certificateCode(fingerprint)).toBe(code);
  });

  it.each(["", "0".repeat(62), "g".repeat(64), "A".repeat(64)])(
    "should refuse %s",
    (fingerprint) => {
      expect(() => installation.certificateCode(fingerprint)).toThrow(ValidationError);
    },
  );
});
