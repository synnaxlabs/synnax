// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import type { Names } from "@/schematic/node/builtins";
import { Part } from "@/schematic/node/common/part";
import { SYMBOL as ISO_CAP } from "@/schematic/node/fittings/ISOCap";
import { SYMBOL as ISO_FILTER } from "@/schematic/node/fittings/ISOFilter";
import { SYMBOL as NOZZLE } from "@/schematic/node/fittings/Nozzle";
import { SYMBOL as THRUSTER } from "@/schematic/node/fittings/Thruster";

/** LINE maps each line part to the kind it draws and its handles. A part keeps the
 * handle keys it had before it was redrawn, so stored pipes stay on their handles. */
const LINE = {
  bell_nozzle: ["bell", Part.END],
  bellows: ["bellows", Part.INLINE],
  blind_flange: ["blind", Part.END],
  cap: ["cap", Part.END],
  drain: ["drain", Part.END],
  filter: ["filter", Part.INLINE],
  flange: ["flange", Part.INLINE],
  flow_straightener: ["straightener", [...Part.INLINE, ["3", "top"], ["4", "bottom"]]],
  heater_element: [
    "heater",
    [
      ["3", "left"],
      ["4", "right"],
    ],
  ],
  instrument_tap: ["tap", [...Part.INLINE, ["3", "top"]]],
  orifice: ["orifice", Part.INLINE],
  orifice_plate: ["plate", Part.INLINE],
  quick_connect: ["quick", Part.INLINE],
  sight_glass: ["sight", Part.INLINE],
  spectacle_blind: ["spectacle", Part.INLINE],
  spectacle_blind_closed: ["spectacleClosed", Part.INLINE],
  spray_nozzle: ["spray", Part.END],
  strainer: ["strainer", Part.INLINE],
  strainer_cone: ["cone", Part.INLINE],
  thermowell: ["well", Part.INLINE],
  union: ["union", Part.INLINE],
  vent: ["vent", Part.INLINE],
} as const satisfies Part.Line;

/** PARTS maps the name of each line part to the function that draws it for a pipe of a
 * given outer width. */
export const PARTS = Part.sized(LINE);

/** BUILTINS maps the name of each built-in fitting symbol to its spec. */
export const BUILTINS = {
  ...Part.specs(LINE),
  iso_cap: ISO_CAP,
  iso_filter: ISO_FILTER,
  nozzle: NOZZLE,
  thruster: THRUSTER,
} as const satisfies Record<string, schematic.symbol.Spec>;

/** NAMES maps the name of each built-in fitting symbol to its names. */
export const NAMES = {
  bell_nozzle: { name: "Bell", label: "Bell nozzle" },
  bellows: { name: "Bellows", label: "Bellows" },
  drain: { name: "Drain", label: "Drain" },
  instrument_tap: { name: "Tap", label: "Instrument tap" },
  quick_connect: { name: "Quick connect", label: "Quick connect" },
  sight_glass: { name: "Sight glass", label: "Sight glass" },
  spectacle_blind: { name: "Spectacle", label: "Spectacle blind" },
  spectacle_blind_closed: { name: "Spectacle shut", label: "Spectacle blind (shut)" },
  spray_nozzle: { name: "Spray", label: "Spray nozzle" },
  thermowell: { name: "Thermowell", label: "Thermowell" },
  union: { name: "Union", label: "Union" },
  blind_flange: { name: "Blind", label: "Blind flange" },
  cap: { name: "Cap", label: "Cap" },
  filter: { name: "Filter", label: "Filter" },
  flange: { name: "Flange", label: "Flange" },
  flow_straightener: { name: "Flow straightener", label: "Flow straightener" },
  heater_element: { name: "Heater", label: "Heater element" },
  iso_cap: { name: "ISO cap", label: "ISO cap" },
  iso_filter: { name: "ISO filter", label: "ISO filter" },
  nozzle: { name: "Nozzle", label: "Nozzle" },
  orifice: { name: "Orifice", label: "Orifice" },
  orifice_plate: { name: "Plate", label: "Orifice plate" },
  strainer: { name: "Strainer", label: "Strainer" },
  strainer_cone: { name: "Cone", label: "Strainer cone" },
  thruster: { name: "Thruster", label: "Thruster" },
  vent: { name: "Vent", label: "Vent" },
} as const satisfies Record<keyof typeof BUILTINS, Names>;
