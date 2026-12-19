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
import { draw, type KindName } from "@/schematic/node/power/drawing";

/** KINDS maps the name of each power device to the kind it draws, in the order of the
 * board: battery and test electronics, switching and protection, then sources and
 * distribution. */
const KINDS = {
  battery: "battery",
  bms: "bms",
  battery_cycler_channel: "cycler",
  dc_power_supply: "supply",
  electronic_load: "eload",
  inverter: "inverter",
  dc_dc_converter: "dcdc",
  load_bank: "bank",
  contactor: "contactor",
  circuit_breaker: "breaker",
  circuit_breaker_drawout: "drawout",
  disconnect_switch: "disconnect",
  fuse: "fuse",
  utility_source: "utility",
  transformer: "transformer",
  bus: "bus",
  ground: "ground",
  ups: "ups",
  drive: "drive",
  power_meter: "meter",
  insulation_monitor: "imd",
} as const satisfies Record<string, KindName>;

/** BUILTINS maps the name of each power device to its spec. */
export const BUILTINS: Record<keyof typeof KINDS, schematic.symbol.Spec> = record.map(
  KINDS,
  (kind: KindName) => draw(kind),
);

/** NAMES maps the name of each power device to its names. */
export const NAMES = {
  battery: { name: "Battery", label: "Battery" },
  bms: { name: "BMS", label: "BMS" },
  battery_cycler_channel: { name: "Battery cycler", label: "Cycler channel" },
  dc_power_supply: { name: "DC power supply", label: "DC power supply" },
  electronic_load: { name: "Electronic load", label: "Electronic load" },
  inverter: { name: "Inverter", label: "Inverter" },
  dc_dc_converter: { name: "DC-DC converter", label: "DC-DC converter" },
  load_bank: { name: "Load bank", label: "Load bank" },
  contactor: { name: "Contactor", label: "Contactor" },
  circuit_breaker: { name: "Circuit breaker", label: "Circuit breaker" },
  circuit_breaker_drawout: { name: "Drawout breaker", label: "Circuit breaker" },
  disconnect_switch: { name: "Disconnect switch", label: "Disconnect switch" },
  fuse: { name: "Fuse", label: "Fuse" },
  utility_source: { name: "Utility source", label: "Utility" },
  transformer: { name: "Transformer", label: "Transformer" },
  bus: { name: "Bus", label: "Bus" },
  ground: { name: "Ground", label: "Ground" },
  ups: { name: "UPS", label: "UPS" },
  drive: { name: "Drive", label: "Drive" },
  power_meter: { name: "Power meter", label: "Power meter" },
  insulation_monitor: { name: "Insulation monitor", label: "Insulation monitor" },
} as const satisfies Record<keyof typeof BUILTINS, Names>;
