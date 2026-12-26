// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { border, type dimensions } from "@synnaxlabs/x";

export const pixelToPercent = (pixel: number, total: number): number =>
  (pixel / total) * 100;

export const DEFAULT_DIMENSIONS: dimensions.Dimensions = { width: 40, height: 80 };
export const DEFAULT_BOX_RADIUS = 3;
export const DEFAULT_STROKE_WIDTH = 2;
export const DEFAULT_RADIUS: border.Radius = border.constructRadius({
  x: 50,
  y: 10,
});
