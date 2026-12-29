// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Custom } from "@/schematic/node/common/custom";
import { defineOnLine, drawFixed, sized } from "@/schematic/node/stands/drawing";

/** DEFINITIONS holds each test stand part by its name. */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  thruster: { name: "Thruster", ...sized("thrust", "fire") },
  injector: { name: "Injector", ...sized("injector", "still") },
  igniter: { name: "Igniter", ...sized("igniter", "fire") },
  gas_generator: { name: "Gas generator", ...sized("generator", "fire") },
  turbopump: { name: "Turbopump", ...sized("turbopump", "machine") },
  solid_rocket_motor: {
    name: "Solid motor",
    label: "Solid rocket motor",
    spec: drawFixed("solidMotor", "fire"),
  },
  hybrid_rocket_motor: {
    name: "Hybrid motor",
    label: "Hybrid rocket motor",
    spec: drawFixed("hybridMotor", "fire"),
  },
  composite_bottle: {
    name: "Composite bottle",
    spec: drawFixed("composite", "still"),
    vessel: true,
  },
  steel_bottle: {
    name: "Steel bottle",
    spec: drawFixed("steel", "still"),
    vessel: true,
  },
  quick_disconnect: {
    name: "Quick disconnect",
    ...defineOnLine("disconnect", "report"),
  },
  vent_stack: { name: "Vent stack", ...sized("vent", "still") },
  flare_stack: { name: "Flare stack", ...sized("flare", "report") },
  linear_actuator: { name: "Linear actuator", spec: drawFixed("actuator", "reading") },
  environmental_chamber: {
    name: "Environmental chamber",
    spec: drawFixed("climate", "machine"),
  },
  temperature_bath: { name: "Temperature bath", spec: drawFixed("bath", "machine") },
  chiller: { name: "Chiller", ...sized("chiller", "machine") },
  axial_fan: { name: "Axial fan", ...defineOnLine("fan", "machine") },
  electric_machine: {
    name: "Electric machine",
    spec: drawFixed("electric", "machine"),
  },
  dynamometer: { name: "Dynamometer", spec: drawFixed("dyno", "machine") },
};
