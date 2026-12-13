// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { type border, type dimensions, xy } from "@synnaxlabs/x";

/** turned returns a radius turned a quarter turn. */
export const turned = (r: border.Radius): border.Radius => ({
  topLeft: xy.swap(r.bottomLeft),
  topRight: xy.swap(r.topLeft),
  bottomRight: xy.swap(r.topRight),
  bottomLeft: xy.swap(r.bottomRight),
});

/**
 * vesselBox returns the box a tank takes when its shape changes: a sphere squares its
 * box, and laying a tank down or standing it up turns its box a quarter turn. A tank
 * with no shape stands up.
 */
export const vesselBox = (
  { width, height }: dimensions.Dimensions,
  from: schematic.VesselShape = "vertical",
  to: schematic.VesselShape = "vertical",
): dimensions.Dimensions => {
  if (from === to) return { width, height };
  if (to === "sphere") {
    const side = Math.min(width, height);
    return { width: side, height: side };
  }
  if (from === "sphere") return { width, height };
  return { width: height, height: width };
};
