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
  key: "exchangers",
  scope: "schematic_symbol",
  name: "Heat exchangers",
  Icon: Icon.Units.Temperature,
  symbols: [
    "heat_exchanger_general",
    "heat_exchanger_m",
    "heat_exchanger_straight_tube",
    "heat_exchanger_floating_head",
    "heat_exchanger_plate",
    "heat_exchanger_plate_fin",
    "heat_exchanger_spiral",
    "heat_exchanger_kettle",
    "heat_exchanger_coil",
    "immersion_coil",
    "heat_exchanger_jacketed",
    "heat_exchanger_pipe_in_pipe",
    "heat_exchanger_air_cooled",
    "heat_exchanger_ambient_vaporizer",
  ],
};
