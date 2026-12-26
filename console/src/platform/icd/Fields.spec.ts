// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { ICD } from "@/platform/icd";

const binary = (...fields: Partial<icd.UnsignedBinaryField>[]): icd.Payload =>
  icd.binaryPayloadZ.parse({
    format: "binary",
    fields: fields.map((f) =>
      icd.binaryFieldZ.parse({ name: "f", kind: "unsigned", ...f }),
    ),
  });

const startBitOf = (payload: icd.Payload): number | undefined => {
  const field = ICD.createMessageField(payload);
  return "startBit" in field ? field.startBit : undefined;
};

describe("ICD.createMessageField", () => {
  it("should start a binary field after the last bit of a little-endian field", () => {
    expect(startBitOf(binary({ startBit: 8, bitLength: 16 }))).toBe(24);
  });

  it("should start a binary field after the byte of a big-endian field", () => {
    // The start bit of a big-endian field is its most significant bit: bit 7 of byte 0.
    const payload = binary({ startBit: 7, bitLength: 8, byteOrder: "big_endian" });
    expect(startBitOf(payload)).toBe(8);
  });

  it("should not overlap a big-endian field that ends in a later byte", () => {
    // Bit 0 of byte 0, all of byte 1, and bits 7 to 1 of byte 2.
    const payload = binary({ startBit: 0, bitLength: 16, byteOrder: "big_endian" });
    expect(startBitOf(payload)).toBe(24);
  });

  it("should start a binary message with no fields at bit 0", () => {
    expect(startBitOf(binary())).toBe(0);
  });
});
