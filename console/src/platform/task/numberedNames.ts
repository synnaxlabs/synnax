// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

const escapeRegex = (text: string): string =>
  text.replace(/[\\^$.|?*+()[\]{}]/g, "\\$&");

/**
 * @returns a pattern that matches each name and each numbered form of it, such as `_2`,
 * which a new channel takes when another one holds its name.
 */
export const numberedNames = (names: string[]): string =>
  `^(?:${names.map(escapeRegex).join("|")})(?:_[0-9]+)?$`;

/** @returns name, or its first numbered form that no taken name holds. */
export const firstFree = (name: string, isTaken: (name: string) => boolean): string => {
  let free = name;
  for (let n = 2; isTaken(free); n++) free = `${name}_${n}`;
  return free;
};
