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
  key: "stands",
  scope: "schematic_symbol",
  name: "Test stands",
  Icon: Icon.Hardware,
  symbols: [
    "thruster",
    "injector",
    "igniter",
    "gas_generator",
    "turbopump",
    "solid_rocket_motor",
    "hybrid_rocket_motor",
    "composite_bottle",
    "steel_bottle",
    "quick_disconnect",
    "vent_stack",
    "flare_stack",
    "linear_actuator",
    "environmental_chamber",
    "temperature_bath",
    "chiller",
    "axial_fan",
    "electric_machine",
    "dynamometer",
  ],
};
