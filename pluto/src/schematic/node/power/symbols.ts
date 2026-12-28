// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Custom } from "@/schematic/node/common/custom";
import { draw } from "@/schematic/node/power/drawing";

/** DEFINITIONS holds each power device by its name, in the order of the board: battery
 * and test electronics, switching and protection, then sources and distribution. */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  battery: { name: "Battery", spec: draw("battery") },
  bms: { name: "BMS", spec: draw("bms") },
  battery_cycler_channel: {
    name: "Battery cycler",
    label: "Cycler channel",
    spec: draw("cycler"),
  },
  dc_power_supply: { name: "DC power supply", spec: draw("supply") },
  electronic_load: { name: "Electronic load", spec: draw("electronicLoad") },
  inverter: { name: "Inverter", spec: draw("inverter") },
  dc_dc_converter: { name: "DC-DC converter", spec: draw("dcConverter") },
  load_bank: { name: "Load bank", spec: draw("bank") },
  contactor: { name: "Contactor", spec: draw("contactor") },
  circuit_breaker: { name: "Circuit breaker", spec: draw("breaker") },
  circuit_breaker_drawout: {
    name: "Drawout breaker",
    label: "Circuit breaker",
    spec: draw("drawout"),
  },
  disconnect_switch: { name: "Disconnect switch", spec: draw("disconnect") },
  fuse: { name: "Fuse", spec: draw("fuse") },
  utility_source: { name: "Utility source", label: "Utility", spec: draw("utility") },
  transformer: { name: "Transformer", spec: draw("transformer") },
  bus: { name: "Bus", spec: draw("bus") },
  ground: { name: "Ground", spec: draw("ground") },
  ups: { name: "UPS", spec: draw("ups") },
  drive: { name: "Drive", spec: draw("drive") },
  power_meter: { name: "Power meter", spec: draw("meter") },
  insulation_monitor: { name: "Insulation monitor", spec: draw("imd") },
};
