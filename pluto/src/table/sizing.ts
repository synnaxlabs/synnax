// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";

/** A row or a column. */
export interface Sized {
  key: string;
  size: number;
}

/**
 * Scales a group of rows or columns so that they keep their proportions.
 * @param start - The group, with its sizes from before the change.
 * @param key - The key of the member that takes the new size.
 * @param size - The new size of that member.
 * @returns the group with its new sizes. The group stops as one when its smallest
 * member reaches the least size of a row or column.
 */
export const scale = (start: Sized[], key: string, size: number): Sized[] => {
  const from = start.find((s) => s.key === key)?.size;
  if (from == null) return [];
  const smallest = Math.min(...start.map((s) => s.size));
  const factor = Math.max(size / from, Math.min(1, table.MIN_CELL_DIM / smallest));
  return start.map((s) => ({ key: s.key, size: Math.round(s.size * factor) }));
};
