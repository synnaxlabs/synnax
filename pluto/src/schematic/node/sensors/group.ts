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
  key: "sensors",
  scope: "schematic_symbol",
  name: "Sensors",
  Icon: Icon.Waveform,
  symbols: [
    "instrument_bubble",
    "instrument_bubble_panel",
    "instrument_bubble_dcs",
    "instrument_bubble_computer",
    "instrument_bubble_sis",
    "pressure_transmitter",
    "differential_pressure_transmitter",
    "temperature_transmitter",
    "level_transmitter",
    "humidity_transmitter",
    "gas_analyzer",
    "process_switch",
    "position_switch",
    "gas_detector",
    "flame_detector",
    "load_cell",
    "strain_gauge",
    "accelerometer",
    "displacement_sensor",
    "speed_sensor",
    "torque_sensor",
    "current_sensor",
    "voltage_sensor",
  ],
};
