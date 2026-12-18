// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import type { Group } from "@/schematic/node/group";

export const GROUP: Group = {
  key: "cryogenics",
  scope: "schematic_symbol",
  name: "Vacuum and cryogenics",
  Icon: Icon.Hardware,
  symbols: [
    "vacuum_chamber",
    "vacuum_gauge",
    "cryopump",
    "ion_pump",
    "cold_trap",
    "residual_gas_analyzer",
    "leak_detector",
    "bake_out_heater",
    "cold_head",
    "temperature_stage",
    "heat_switch",
    "dilution_unit",
    "superconducting_magnet",
    "radiation_shield",
    "dewar",
    "phase_separator",
  ],
};
