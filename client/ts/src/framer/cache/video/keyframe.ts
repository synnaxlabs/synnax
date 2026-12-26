// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { isVideoKeyframe, type Series } from "@synnaxlabs/x";

/**
 * @returns the position of the first or the last keyframe among the first count samples
 * of a video series, or -1 when they hold none.
 */
export const findKeyframe = (
  series: Series,
  which: "first" | "last",
  count: number = series.length,
): number => {
  let found = -1;
  let i = 0;
  for (const sample of series as Series<Uint8Array<ArrayBuffer>>) {
    if (i === count) break;
    if (isVideoKeyframe(sample)) {
      found = i;
      if (which === "first") break;
    }
    i++;
  }
  return found;
};
