// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Custom } from "@/schematic/node/common/custom";
import { defineOnLine, drawFixed, sized } from "@/schematic/node/cryogenics/drawing";

/** DEFINITIONS holds each vacuum or cryogenic part by its name. A part with ends of its
 * own draws both flange faces where a pipe meets it. */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  vacuum_chamber: {
    name: "Vacuum chamber",
    ...sized("chamber", "still"),
    ownEnds: true,
    vessel: true,
  },
  vacuum_gauge: { name: "Vacuum gauge", ...sized("gauge", "reading"), ownEnds: true },
  cryopump: { name: "Cryopump", ...sized("cryopump", "machine"), ownEnds: ["1"] },
  ion_pump: { name: "Ion pump", ...sized("ionPump", "machine"), ownEnds: true },
  cold_trap: { name: "Cold trap", ...sized("coldTrap", "still"), ownEnds: ["1", "2"] },
  residual_gas_analyzer: {
    name: "Residual gas analyzer",
    ...sized("rga", "switch"),
    ownEnds: true,
  },
  leak_detector: {
    name: "Leak detector",
    ...sized("leakDetector", "machine"),
    ownEnds: true,
  },
  bake_out_heater: { name: "Bake-out heater", ...defineOnLine("bakeOut", "switch") },
  cold_head: { name: "Cold head", spec: drawFixed("coldHead", "machine") },
  temperature_stage: {
    name: "Stage",
    label: "Temperature stage",
    spec: drawFixed("stage", "switch"),
  },
  heat_switch: { name: "Heat switch", spec: drawFixed("heatSwitch", "switch") },
  dilution_unit: { name: "Dilution unit", ...sized("dilution", "switch") },
  superconducting_magnet: {
    name: "Magnet",
    label: "Superconducting magnet",
    spec: drawFixed("magnet", "report"),
  },
  radiation_shield: {
    name: "Shield",
    label: "Radiation shield",
    ...sized("shield", "still"),
  },
  dewar: { name: "Dewar", spec: drawFixed("dewar", "still"), vessel: true },
  phase_separator: {
    name: "Phase separator",
    ...sized("separator", "still"),
    vessel: true,
  },
};
