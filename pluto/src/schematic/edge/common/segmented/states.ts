// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { Flow } from "@/schematic/flow";
const MESSAGES: schematic.symbol.NumberState = {
  ...Flow.RATE,
  key: "messages",
  name: "Messages",
};

const TUBE = [Flow.ACTIVE, Flow.RATE, Flow.CONTENTS];
const STATES = {
  pipe: TUBE,
  hose: TUBE,
  jacketed: TUBE,
  hydraulic: TUBE,
  pneumatic: TUBE,
  capillary: [Flow.CONTENTS],
  data: [MESSAGES],
  electric: [Flow.RATE],
  connection: [Flow.RATE],
  vacuum: [Flow.RATE],
  power: [Flow.RATE],
} satisfies Record<schematic.EdgeConfigType, schematic.symbol.State[]>;

/** @returns the states a line can read, in the order its properties show them. */
export const states = (variant: schematic.EdgeConfigType): schematic.symbol.State[] =>
  STATES[variant];

/** Keeps only the sources and overrides the new line type understands. */
export const changeVariant = (
  config: schematic.EdgeConfig,
  variant: schematic.EdgeConfigType,
): schematic.EdgeConfig => ({
  ...config,
  variant,
  states: config.states.filter((b) => states(variant).some((s) => s.key === b.key)),
});
