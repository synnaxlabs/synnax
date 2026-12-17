// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { record } from "@synnaxlabs/x";

import type { Names } from "@/schematic/node/builtins";
import { Primitive } from "@/schematic/node/common/primitive";
import { coil, sized } from "@/schematic/node/exchangers/drawing";

const px = (units: number): number =>
  Math.round(units * Primitive.BASE_SCALE * 100) / 100;

/** SIZED fits the pipes and keeps each exchanger in its original frame. */
export const SIZED = {
  heat_exchanger_m: sized("uTube", { width: px(66), height: px(66) }),
  heat_exchanger_straight_tube: sized("fixedTubeSheet", {
    width: px(199),
    height: px(48),
  }),
  heat_exchanger_floating_head: sized("floatingHead"),
  heat_exchanger_kettle: sized("kettle"),
  heat_exchanger_plate: sized("plates"),
  heat_exchanger_plate_fin: sized("plateFin"),
  heat_exchanger_jacketed: sized("jacketed"),
  heat_exchanger_pipe_in_pipe: sized("pipeInPipe"),
  heat_exchanger_air_cooled: sized("airCooled"),
  heat_exchanger_ambient_vaporizer: sized("vaporizer"),
  heat_exchanger_general: sized("general", { width: px(66), height: px(66) }),
  heat_exchanger_spiral: sized("spiral"),
  heat_exchanger_coil: sized("bath"),
};

/** FIXED_ENDS holds exchangers that flange their own ports. */
export const FIXED_ENDS: ReadonlySet<string> = new Set<keyof typeof SIZED>([
  "heat_exchanger_plate",
]);

/** BUILTINS maps the name of each built-in heat exchanger to its spec. */
export const BUILTINS: Record<
  keyof typeof SIZED | "immersion_coil",
  schematic.symbol.Spec
> = {
  ...record.map(SIZED, (s) => s.draw()),
  immersion_coil: coil(),
};

/** NAMES maps the name of each built-in heat exchanger to its names. */
export const NAMES = {
  heat_exchanger_general: { name: "General", label: "General heat exchanger" },
  heat_exchanger_m: { name: "U tube", label: "U tube heat exchanger" },
  heat_exchanger_straight_tube: {
    name: "Fixed tube sheet",
    label: "Fixed tube sheet heat exchanger",
  },
  heat_exchanger_floating_head: {
    name: "Floating head",
    label: "Floating head heat exchanger",
  },
  heat_exchanger_kettle: { name: "Kettle reboiler", label: "Kettle reboiler" },
  heat_exchanger_plate: { name: "Plate and frame", label: "Plate heat exchanger" },
  heat_exchanger_plate_fin: { name: "Plate fin", label: "Plate fin heat exchanger" },
  heat_exchanger_spiral: { name: "Spiral", label: "Spiral heat exchanger" },
  heat_exchanger_coil: { name: "Coil in a bath", label: "Coil heat exchanger" },
  immersion_coil: { name: "Immersion coil", label: "Immersion coil" },
  heat_exchanger_jacketed: { name: "Jacketed vessel", label: "Jacketed vessel" },
  heat_exchanger_pipe_in_pipe: {
    name: "Pipe in pipe",
    label: "Pipe in pipe heat exchanger",
  },
  heat_exchanger_air_cooled: { name: "Air cooler", label: "Air cooler" },
  heat_exchanger_ambient_vaporizer: {
    name: "Ambient vaporizer",
    label: "Ambient vaporizer",
  },
} as const satisfies Record<keyof typeof BUILTINS, Names>;
