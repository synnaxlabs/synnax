// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { BUILTINS, FRAMED } from "@/schematic/node/builtins";
import { Custom } from "@/schematic/node/common/custom";
import { Exchangers } from "@/schematic/node/exchangers";
import { Sensors } from "@/schematic/node/sensors";

export type Dimension = Custom.Dimension;
export type DimensionKey = Dimension["key"];

/** The lengths a symbol exposes, measured in its frame before scaling or turning. */
export const dimensionsOf = (
  config: schematic.SymbolNodeConfig,
  tubes?: Custom.Tubes,
): Dimension[] => {
  const { spec } = config;
  if (spec.type !== "builtin") return [];
  if (Sensors.isProbe(spec.name))
    return [
      Sensors.probeDimension(
        spec.name,
        BUILTINS.get(spec.name)!,
        config,
        Custom.widest(tubes),
      ),
    ];
  if (Sensors.isMountable(spec.name))
    return [
      Sensors.mountingDimension(
        spec.name,
        BUILTINS.get(spec.name)!,
        config,
        Custom.widest(tubes),
      ),
    ];
  if (spec.name === "immersion_coil") return Exchangers.coilDimensions(config);
  return FRAMED.get(spec.name)?.dimensions?.(config, tubes) ?? [];
};
