// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { dimensions as base } from "@synnaxlabs/x";

/** Derives integer pixel dimensions from a canvas TextMetrics result. */
export const dimensionsFromMetrics = (metrics: TextMetrics): base.Dimensions => ({
  width: Math.trunc(
    Math.abs(metrics.actualBoundingBoxLeft) + Math.abs(metrics.actualBoundingBoxRight),
  ),
  height: Math.trunc(
    Math.abs(metrics.actualBoundingBoxAscent) +
      Math.abs(metrics.actualBoundingBoxDescent),
  ),
});
