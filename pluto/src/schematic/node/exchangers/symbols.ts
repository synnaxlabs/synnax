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
import type { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";
import {
  type Behavior,
  coil,
  draw,
  type KindName,
  sized,
} from "@/schematic/node/exchangers/drawing";

/** Exchanger is the kind an exchanger draws and what it shows. */
type Exchanger = readonly [kind: KindName, behavior: Behavior];

/**
 * OLD holds the fixed drawings that keep their old boxes, in built-in drawing units.
 */
const OLD = {
  heat_exchanger_m: ["uTube", 66, 66],
  heat_exchanger_straight_tube: ["fixedTubeSheet", 199, 48],
} as const satisfies Record<
  string,
  readonly [kind: KindName, width: number, height: number]
>;

/** NEW holds fixed drawings that keep their own boxes. */
const NEW = {
  heat_exchanger_floating_head: ["floatingHead", "still"],
  heat_exchanger_kettle: ["kettle", "still"],
  heat_exchanger_plate: ["plates", "still"],
  heat_exchanger_plate_fin: ["plateFin", "still"],
  heat_exchanger_jacketed: ["jacketed", "still"],
  heat_exchanger_pipe_in_pipe: ["pipeInPipe", "still"],
  heat_exchanger_air_cooled: ["airCooled", "machine"],
  heat_exchanger_ambient_vaporizer: ["vaporizer", "still"],
} as const satisfies Record<string, Exchanger>;

/** FIXED_ENDS holds the exchangers that flange their own ports, so the pipes on them
 * draw no ends look. */
export const FIXED_ENDS: ReadonlySet<string> = new Set<keyof typeof NEW>([
  "heat_exchanger_plate",
]);

const px = (units: number): number =>
  Math.round(units * Primitive.BASE_SCALE * 100) / 100;

const PASSAGES = {
  heat_exchanger_general: sized("general", { width: px(66), height: px(66) }),
  heat_exchanger_spiral: sized("spiral"),
  heat_exchanger_coil: sized("bath"),
};

/** BUILTINS maps the name of each built-in heat exchanger to its spec. */
export const BUILTINS: Record<
  keyof typeof OLD | keyof typeof NEW | keyof typeof PASSAGES | "immersion_coil",
  schematic.symbol.Spec
> = {
  ...record.map(OLD, ([kind]) => draw(kind, "still", true)),
  ...record.map(NEW, ([kind, behavior]: Exchanger) => draw(kind, behavior)),
  ...record.map(PASSAGES, (s) => s.draw()),
  immersion_coil: coil(),
};

/** SIZED holds exchangers that draw for their pipes or keep a previous box. */
export const SIZED: Record<keyof typeof OLD | keyof typeof PASSAGES, Custom.Sized> = {
  ...PASSAGES,
  ...record.map(OLD, ([, width, height], name) => ({
    frame: { dimensions: { width: px(width), height: px(height) } },
    draw: () => BUILTINS[name],
  })),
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
