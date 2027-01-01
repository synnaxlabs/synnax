// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type bounds, color } from "@synnaxlabs/x";

// The room past the last limit of a strip that starts at 0, as a part of the strip
// before it.
const MARGIN = 0.25;
// The room past the first and last limits of any other strip, as a part of the range
// between them, so a value past either one has room to move.
const OPEN_MARGIN = 0.35;

/**
 * Picks the values at the ends of a strip from its bands alone, so the strip does not
 * move as its value does. A strip with no low limit and no threshold below 0 starts at
 * 0. Any other strip reaches past its first and last limits.
 * @param bands - The bands, in ascending order of threshold.
 */
export const extent = (bands: color.Band[]): bounds.Bounds => {
  const isOpen = color.isOpenBelow(bands);
  const first = bands.at(isOpen ? 1 : 0)?.threshold ?? 0;
  const last = bands.at(-1)?.threshold ?? 0;
  if (!isOpen && first >= 0) return { lower: 0, upper: last + MARGIN * (last || 1) };
  // One limit has no range, so the strip reaches as far past it as it is from 0.
  const room = first === last ? Math.abs(last) || 1 : OPEN_MARGIN * (last - first);
  return { lower: first - room, upper: last + room };
};
