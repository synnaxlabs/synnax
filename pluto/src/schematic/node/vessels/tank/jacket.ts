// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { xy } from "@synnaxlabs/x";

/** JACKET_GAP is the distance between a jacket and the vessel inside it. */
export const JACKET_GAP = 16;

/** JacketConfig is the config of a tank that draws as the jacket of another tank. */
export interface JacketConfig extends schematic.TankNodeConfig {
  jacketCoverage: number;
}

/** isJacket returns whether the config draws the jacket of a tank. */
export const isJacket = (
  config: schematic.ElementConfig | undefined,
): config is JacketConfig =>
  config?.variant === "tank" && config.jacketCoverage != null;

/** jacketOf returns where a jacket sits around a tank, and the outline it takes. */
export const jacketOf = (
  position: xy.XY,
  {
    dimensions: { width, height },
    shape,
    heads,
    borderRadius,
  }: schematic.TankNodeConfig,
  coverage: number,
) => {
  const covered = (height * coverage) / 100;
  return {
    position: xy.translate(position, { x: -JACKET_GAP, y: height - covered }),
    dimensions: { width: width + 2 * JACKET_GAP, height: covered + JACKET_GAP },
    shape,
    heads,
    borderRadius,
  };
};
