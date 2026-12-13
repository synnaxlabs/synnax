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
import { type KindName, sized } from "@/schematic/node/flowmeters/drawing";

/** Meter is the kind a flowmeter draws, and the width of the box it keeps. */
type Meter = readonly [kind: KindName, width: number];

/** HEIGHT is the height of the box each flowmeter keeps, in the units of built-in
 * drawings. */
const HEIGHT = 36;

/**
 * METERS maps the name of each built-in flowmeter to the kind it draws, and the width
 * of the box it had before flowmeters drew from code, in the units of built-in
 * drawings. A new meter keeps the box of the general meter, so a change of symbol
 * between meters moves no pipe.
 */
const METERS = {
  flowmeter_general: ["general", 71],
  flowmeter_coriolis: ["coriolis", 71],
  flowmeter_electromagnetic: ["magnetic", 71],
  flowmeter_turbine: ["turbine", 71],
  flowmeter_pulse: ["vortex", 71],
  flowmeter_ultrasonic: ["ultrasonic", 71],
  flowmeter_thermal_mass: ["thermal", 71],
  flowmeter_positive_displacement: ["oval", 72],
  flowmeter_ring_piston: ["piston", 71],
  flowmeter_float_sensor: ["rotameter", 71],
  flowmeter_variable_area: ["variable", 71],
  flowmeter_orifice: ["orifice", 72],
  flowmeter_nozzle: ["nozzle", 71],
  flowmeter_venturi: ["venturi", 71],
} as const satisfies Record<string, Meter>;

const px = (units: number): number =>
  Math.round(units * Primitive.BASE_SCALE * 100) / 100;

/** SIZED maps the name of each flowmeter to how it draws for the width of its pipe. */
export const SIZED: Record<string, Custom.Sized> = record.map(
  METERS,
  ([kind, width]: Meter) => sized(kind, { width: px(width), height: px(HEIGHT) }),
);

/** BUILTINS maps the name of each built-in flowmeter to its spec, drawn for a pipe of
 * the default width. */
export const BUILTINS: Record<string, schematic.symbol.Spec> = record.map(SIZED, (s) =>
  s.draw(),
);

/** NAMES maps the name of each built-in flowmeter to its names. */
export const NAMES = {
  flowmeter_general: { name: "General", label: "General flowmeter" },
  flowmeter_coriolis: { name: "Coriolis", label: "Coriolis flowmeter" },
  flowmeter_electromagnetic: {
    name: "Electromagnetic",
    label: "Electromagnetic flowmeter",
  },
  flowmeter_turbine: { name: "Turbine", label: "Turbine flowmeter" },
  flowmeter_pulse: { name: "Vortex", label: "Vortex flowmeter" },
  flowmeter_ultrasonic: { name: "Ultrasonic", label: "Ultrasonic flowmeter" },
  flowmeter_thermal_mass: { name: "Thermal mass", label: "Thermal mass flowmeter" },
  flowmeter_positive_displacement: { name: "Oval gear", label: "Oval gear flowmeter" },
  flowmeter_ring_piston: { name: "Ring piston", label: "Ring piston flowmeter" },
  flowmeter_float_sensor: { name: "Rotameter", label: "Rotameter" },
  flowmeter_variable_area: { name: "Variable area", label: "Variable area flowmeter" },
  flowmeter_orifice: { name: "Orifice", label: "Orifice flowmeter" },
  flowmeter_nozzle: { name: "Flow nozzle", label: "Flow nozzle" },
  flowmeter_venturi: { name: "Venturi", label: "Venturi flowmeter" },
} as const satisfies Record<keyof typeof METERS, Names>;
