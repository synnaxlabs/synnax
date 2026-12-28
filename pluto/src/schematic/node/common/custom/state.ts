// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { AT_REST } from "@/schematic/node/common/custom/builtin";

/** Reading is what one state of a symbol reads. */
export interface Reading {
  /** value is the value of the state, or NaN while its channel has no data. */
  value: number;
  /** stale is true while the data of the state is stale. */
  stale?: boolean;
}

/**
 * Readings holds the reading of each state of a symbol that has a source, by its key. A
 * state with no reading, or with no data, reads its default entry, or the lower bound
 * of a number state.
 */
export type Readings = ReadonlyMap<string, Reading>;

/** NO_READINGS are the readings of a symbol whose states have no source. */
export const NO_READINGS: Readings = new Map();

/**
 * @returns the value of the state after its match. With no value, or a NaN value, a
 * number state reads its lower bound, and an enumeration state reads its default entry,
 * which needs no match.
 */
export const matched = (state: schematic.symbol.State, value?: number): number => {
  if (value == null || Number.isNaN(value))
    return state.type === "enumeration" ? state.default : state.bounds.lower;
  if (state.type !== "enumeration" || state.match.type === "exact") return value;
  const { lower, upper } = state.match.bounds;
  return value >= lower && value < upper ? 1 : 0;
};

/**
 * @returns the value that state draws at value. Driven equipment whose channel has no
 * data draws at rest, in the looks of its rest entry. Any other state draws its match.
 */
export const drawn = (state: schematic.symbol.State, value?: number): number => {
  const rest =
    state.type === "enumeration" && state.enumeration != null
      ? AT_REST.get(state.enumeration)
      : undefined;
  return rest != null && Number.isNaN(value) ? rest : matched(state, value);
};

/**
 * @returns whether look applies while the states of a symbol read readings. A look on a
 * state that states lacks never applies.
 */
export const applies = (
  look: schematic.symbol.Look,
  states: ReadonlyMap<string, schematic.symbol.State>,
  readings: Readings,
): boolean => {
  if (look.when == null) return true;
  const state = states.get(look.when.state);
  return (
    state != null &&
    look.when.values.includes(drawn(state, readings.get(state.key)?.value))
  );
};
