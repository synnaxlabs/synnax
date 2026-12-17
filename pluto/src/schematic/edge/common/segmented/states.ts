// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { RATE } from "@/schematic/flow/rate";
export const CONTENTS: schematic.symbol.EnumerationState = {
  type: "enumeration",
  key: "contents",
  name: "Contents",
  enumeration: "9378b5d6-2281-49e9-ba44-98eff63d2cec",
  default: 2,
  match: { type: "exact" },
};

const MESSAGES: schematic.symbol.NumberState = {
  ...RATE,
  key: "messages",
  name: "Messages",
};

const TUBE = [CONTENTS, RATE];
const STATES = {
  pipe: TUBE,
  hose: TUBE,
  jacketed: TUBE,
  hydraulic: TUBE,
  pneumatic: TUBE,
  capillary: [CONTENTS],
  data: [MESSAGES],
  electric: [RATE],
  connection: [RATE],
  vacuum: [RATE],
  power: [RATE],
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
