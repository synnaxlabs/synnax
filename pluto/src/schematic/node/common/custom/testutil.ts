// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import type { Custom } from "@/schematic/node/common/custom";

/**
 * @returns the readings of spec with each state at value, or at its own value in a map.
 * A state that the map lacks has no source.
 */
export const createReadings = (
  { states }: Pick<schematic.symbol.Spec, "states">,
  value: number | ReadonlyMap<string, number>,
): Custom.Readings => {
  const values =
    typeof value === "number" ? states.map(({ key }) => [key, value] as const) : value;
  return new Map(Array.from(values, ([key, v]) => [key, { value: v }]));
};
