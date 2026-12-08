// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";

/** Rect is a box as its four edges, so a test of one allocates nothing. */
export interface Rect {
  left: number;
  right: number;
  top: number;
  bottom: number;
}

/** construct returns the edges of b, grown by margin on each side. */
export const construct = (b: box.Box, margin = 0): Rect => ({
  left: box.left(b) - margin,
  right: box.right(b) + margin,
  top: box.top(b) - margin,
  bottom: box.bottom(b) + margin,
});
