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
  key: "fittings",
  scope: "schematic_symbol",
  name: "Fittings",
  Icon: Icon.Fitting,
  symbols: [
    "flange",
    "blind_flange",
    "union",
    "spectacle_blind",
    "spectacle_blind_closed",
    "bellows",
    "sight_glass",
    "quick_connect",
    "instrument_tap",
    "thermowell",
    "drain",
    "spray_nozzle",
    "bell_nozzle",
    "cap",
    "filter",
    "flow_straightener",
    "heater_element",
    "iso_cap",
    "iso_filter",
    "nozzle",
    "orifice",
    "orifice_plate",
    "strainer",
    "strainer_cone",
    "thruster",
    "vent",
  ],
};
