// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Custom } from "@/schematic/node/common/custom";
import { Part } from "@/schematic/node/common/part";
import { SYMBOL as NOZZLE } from "@/schematic/node/fittings/Nozzle";

/** DEFINITIONS holds each fitting, safety, and process symbol by its name. A part keeps
 * the handle keys it had before it was redrawn, so stored pipes stay on their
 * handles. */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  bell_nozzle: { name: "Bell", label: "Bell nozzle", ...Part.define("bell", Part.END) },
  bellows: { name: "Bellows", ...Part.define("bellows", Part.INLINE) },
  blind_flange: {
    name: "Blind",
    label: "Blind flange",
    ...Part.define("blind", Part.END),
    pipeSized: true,
  },
  cap: { name: "Cap", ...Part.define("cap", Part.END), pipeSized: true },
  drain: { name: "Drain", ...Part.define("drain", Part.END), pipeSized: true },
  filter: { name: "Filter", ...Part.define("filter", Part.INLINE) },
  flange: { name: "Flange", ...Part.define("flange", Part.INLINE), pipeSized: true },
  flow_straightener: {
    name: "Flow straightener",
    ...Part.define("straightener", [...Part.INLINE, ["3", "top"], ["4", "bottom"]]),
  },
  heater_element: {
    name: "Heater",
    label: "Heater element",
    ...Part.define("heater", [
      ["3", "left"],
      ["4", "right"],
    ]),
  },
  instrument_tap: {
    name: "Tap",
    label: "Instrument tap",
    ...Part.define("tap", [...Part.INLINE, ["3", "top"]]),
    pipeSized: true,
  },
  orifice: { name: "Orifice", ...Part.define("orifice", Part.INLINE) },
  orifice_plate: {
    name: "Plate",
    label: "Orifice plate",
    ...Part.define("plate", Part.INLINE),
  },
  quick_connect: { name: "Quick connect", ...Part.define("quick", Part.INLINE) },
  sight_glass: { name: "Sight glass", ...Part.define("sight", Part.INLINE) },
  spectacle_blind: {
    name: "Spectacle",
    label: "Spectacle blind",
    ...Part.define("spectacle", Part.INLINE),
  },
  spectacle_blind_closed: {
    name: "Spectacle shut",
    label: "Spectacle blind (shut)",
    ...Part.define("spectacleClosed", Part.INLINE),
  },
  spray_nozzle: {
    name: "Spray",
    label: "Spray nozzle",
    ...Part.define("spray", Part.END),
  },
  strainer: { name: "Strainer", ...Part.define("strainer", Part.INLINE) },
  strainer_cone: {
    name: "Cone",
    label: "Strainer cone",
    ...Part.define("cone", Part.INLINE),
  },
  thermowell: { name: "Thermowell", ...Part.defineWell() },
  union: { name: "Union", ...Part.define("union", Part.INLINE), pipeSized: true },
  vent: { name: "Vent", ...Part.define("vent", Part.INLINE), pipeSized: true },
  nozzle: { name: "Nozzle", spec: NOZZLE },
  burst_disc: { name: "Burst disc", ...Part.define("disc", Part.END) },
  flame_arrestor: {
    name: "Standard",
    label: "Flame arrestor",
    ...Part.define("flameArrestor", Part.INLINE),
  },
  flame_arrestor_detonation: {
    name: "Detonation-proof",
    label: "Flame arrestor (detonation-proof)",
    ...Part.define("detonationArrestor", Part.INLINE),
  },
  flame_arrestor_explosion: {
    name: "Explosion-proof",
    label: "Flame arrestor (explosion-proof)",
    ...Part.define("explosionArrestor", Part.INLINE),
  },
  flame_arrestor_fire_res: {
    name: "Fire resistant",
    label: "Flame arrestor (fire resistant)",
    ...Part.define("fireArrestor", Part.INLINE),
  },
  flame_arrestor_fire_res_detonation: {
    name: "Fire resistant and detonation-proof",
    label: "Flame arrestor (fire resistant and detonation-proof)",
    ...Part.define("fireDetonationArrestor", Part.INLINE),
  },
  static_mixer: {
    name: "Static mixer",
    ...Part.define("mixer", [...Part.INLINE, ["3", "top"], ["4", "bottom"]]),
  },
};
