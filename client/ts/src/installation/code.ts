// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ValidationError } from "@/errors";

const FINGERPRINT = /^[0-9a-f]{64}$/;
// The alphabet of base 32 in RFC 4648, which has no 0, 1, 8, or 9.
const ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
const LETTERS = 16;
const BITS_PER_LETTER = 5;
const BITS_PER_HEX_DIGIT = 4;
const HEX_DIGITS = (LETTERS * BITS_PER_LETTER) / BITS_PER_HEX_DIGIT;

/**
 * Makes the short code that a person compares on two screens before they trust the
 * certificate authority of a Core, such as `K7QF-2M5D-XH4T-6RWC`. It holds the first 80
 * bits of the fingerprint.
 * @param fingerprint - The SHA-256 of the certificate, as {@link Authority} has it.
 * @returns 16 letters in groups of four.
 * @throws {ValidationError} if the fingerprint is not a SHA-256 in small hexadecimal.
 */
export const certificateCode = (fingerprint: string): string => {
  if (!FINGERPRINT.test(fingerprint))
    throw new ValidationError(`${fingerprint} is not a SHA-256 in hexadecimal`);
  const bits = BigInt(`0x${fingerprint.slice(0, HEX_DIGITS)}`);
  const letters = Array.from({ length: LETTERS }, (_, i) => {
    const shift = BigInt((LETTERS - 1 - i) * BITS_PER_LETTER);
    return ALPHABET[Number((bits >> shift) & 31n)];
  });
  return letters.join("").replace(/.{4}(?=.)/g, "$&-");
};
