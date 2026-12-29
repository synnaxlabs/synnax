// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Custom } from "@/schematic/node/common/custom";
import { Sketch } from "@/schematic/node/common/sketch";
import { type KindName, sized } from "@/schematic/node/flowmeters/drawing";

const { px } = Sketch;

/** meter returns how a flowmeter of kind draws inside the box it had before flowmeters
 * drew from code, width by 36 in the units of built-in drawings. A new meter keeps the
 * box of the general meter. */
const meter = (kind: KindName, width: number = 71) => ({
  ...sized(kind, { width: px(width), height: px(36) }),
  inline: true,
});

/** DEFINITIONS holds each flowmeter by its name. */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  flowmeter_general: {
    name: "General",
    label: "General flowmeter",
    ...meter("general"),
  },
  flowmeter_coriolis: {
    name: "Coriolis",
    label: "Coriolis flowmeter",
    ...meter("coriolis"),
  },
  flowmeter_electromagnetic: {
    name: "Electromagnetic",
    label: "Electromagnetic flowmeter",
    ...meter("magnetic"),
  },
  flowmeter_turbine: {
    name: "Turbine",
    label: "Turbine flowmeter",
    ...meter("turbine"),
  },
  flowmeter_pulse: { name: "Vortex", label: "Vortex flowmeter", ...meter("vortex") },
  flowmeter_ultrasonic: {
    name: "Ultrasonic",
    label: "Ultrasonic flowmeter",
    ...meter("ultrasonic"),
  },
  flowmeter_thermal_mass: {
    name: "Thermal mass",
    label: "Thermal mass flowmeter",
    ...meter("thermal"),
  },
  flowmeter_positive_displacement: {
    name: "Oval gear",
    label: "Oval gear flowmeter",
    ...meter("oval", 72),
  },
  flowmeter_ring_piston: {
    name: "Ring piston",
    label: "Ring piston flowmeter",
    ...meter("piston"),
  },
  flowmeter_float_sensor: { name: "Rotameter", ...meter("rotameter") },
  flowmeter_variable_area: {
    name: "Variable area",
    label: "Variable area flowmeter",
    ...meter("variable"),
  },
  flowmeter_orifice: {
    name: "Orifice",
    label: "Orifice flowmeter",
    ...meter("orifice", 72),
  },
  flowmeter_nozzle: { name: "Flow nozzle", ...meter("nozzle") },
  flowmeter_venturi: {
    name: "Venturi",
    label: "Venturi flowmeter",
    ...meter("venturi"),
  },
};
