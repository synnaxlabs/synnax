// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { type Draw, tubular } from "@/schematic/edge/spec";
import { Flow } from "@/schematic/flow";
import { Form } from "@/schematic/node/common/form";
import type { ColorFallback } from "@/schematic/node/spec";

interface Kind {
  name: string;
  draw: Draw;
  /** wire is true for a line that carries a signal on a conductor. */
  wire?: boolean;
  states: schematic.symbol.State[];
}

const TUBE = [Flow.FLOW, Flow.CONTENTS];

const MESSAGES: schematic.symbol.NumberState = {
  ...Flow.FLOW,
  key: "messages",
  name: "Messages",
};

/** VARIANTS holds what sets each kind of line apart, in the order a picker lists
 * them. */
export const VARIANTS: Record<schematic.EdgeConfigType, Kind> = {
  pipe: { name: "Pipe", draw: "tube", states: TUBE },
  hose: { name: "Hose", draw: "hose", states: TUBE },
  jacketed: { name: "Jacketed", draw: "jacketed", states: TUBE },
  connection: { name: "Connection", draw: {}, states: [Flow.FLOW] },
  capillary: { name: "Capillary", draw: { glyph: "cross" }, states: [Flow.CONTENTS] },
  vacuum: { name: "Vacuum", draw: "vacuum", states: [Flow.FLOW] },
  power: { name: "Power", draw: { heavy: true }, wire: true, states: [Flow.FLOW] },
  electric: {
    name: "Electric signal",
    draw: { dashed: true },
    wire: true,
    states: [Flow.FLOW],
  },
  pneumatic: { name: "Pneumatic signal", draw: "pneumatic", states: TUBE },
  hydraulic: { name: "Hydraulic signal", draw: "hydraulic", states: TUBE },
  data: { name: "Data", draw: { glyph: "circle" }, wire: true, states: [MESSAGES] },
};

const signalFallback: ColorFallback = (theme) => theme.colors.gray.l9;

/** @returns what gives the color of a line of the kind that has none of its own. It is
 * the color that the line layer draws. */
export const strokeFallbackOf = (variant: schematic.EdgeConfigType): ColorFallback =>
  tubular(VARIANTS[variant].draw) ? Form.defaultFallback : signalFallback;

/** changeVariant turns a line into another kind, and keeps only the bindings that the
 * new kind reads. */
export const changeVariant = (
  config: schematic.EdgeConfig,
  variant: schematic.EdgeConfigType,
): schematic.EdgeConfig => ({
  ...config,
  variant,
  states: config.states.filter(({ key }) =>
    VARIANTS[variant].states.some((s) => s.key === key),
  ),
});
