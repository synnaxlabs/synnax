// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { definitionOf } from "@/schematic/node/builtins";
import type { Custom } from "@/schematic/node/common/custom";

export type Dimension = Custom.Dimension;
export type DimensionKey = Dimension["key"];

/** The lengths a symbol exposes, measured in its frame before scaling or turning. */
export const dimensionsOf = (
  config: schematic.SymbolNodeConfig,
  tubes?: Custom.Tubes,
): Dimension[] => definitionOf(config.spec)?.dimensions?.(config, tubes) ?? [];
