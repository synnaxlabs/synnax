// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

const ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz";
const ALPHANUMERIC = `0123456789${ALPHABET}`;

export const LENGTH = 11;

// Not cryptographically secure.
const random = (alphabet: string, length: number): string => {
  let out = "";
  for (let i = 0; i < length; i++)
    out += alphabet.charAt(Math.floor(Math.random() * alphabet.length));
  return out;
};

/**
 * Creates a unique alphanumeric string of length 11. The returned id always begins with
 * a letter to disambiguate from values that can be potentially interpreted as numbers.
 * @returns A unique alphanumeric string.
 */
export const create = (): string =>
  `${random(ALPHABET, 1)}${random(ALPHANUMERIC, LENGTH - 1)}`;
