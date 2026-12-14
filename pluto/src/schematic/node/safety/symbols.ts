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
import { SYMBOL as ISO_BURST_DISC } from "@/schematic/node/safety/IsoBurstDisc";

/** LINE maps each line part to the kind it draws and its handles. A part keeps the
 * handle keys it had before it was redrawn, so stored pipes stay on their handles. */
const LINE = {
  burst_disc: ["disc", Part.END],
  flame_arrestor: ["flameArrestor", Part.INLINE],
  flame_arrestor_detonation: ["detonationArrestor", Part.INLINE],
  flame_arrestor_explosion: ["explosionArrestor", Part.INLINE],
  flame_arrestor_fire_res: ["fireArrestor", Part.INLINE],
  flame_arrestor_fire_res_detonation: ["fireDetonationArrestor", Part.INLINE],
} as const satisfies Part.Line;

/** PARTS maps the name of each line part to the function that draws it for a pipe of a
 * given outer width. */
export const PARTS = Part.sized(LINE);

/** BUILTINS maps the name of each built-in safety symbol to its spec. */
export const BUILTINS = {
  ...Part.specs(LINE),
  iso_burst_disc: ISO_BURST_DISC,
} as const satisfies Record<string, schematic.symbol.Spec>;

/** NAMES maps the name of each built-in safety symbol to its names. */
export const NAMES = {
  burst_disc: { name: "Standard", label: "Burst disc" },
  flame_arrestor: { name: "Standard", label: "Flame arrestor" },
  flame_arrestor_detonation: {
    name: "Detonation-proof",
    label: "Flame arrestor (detonation-proof)",
  },
  flame_arrestor_explosion: {
    name: "Explosion-proof",
    label: "Flame arrestor (explosion-proof)",
  },
  flame_arrestor_fire_res: {
    name: "Fire resistant",
    label: "Flame arrestor (fire resistant)",
  },
  flame_arrestor_fire_res_detonation: {
    name: "Fire resistant and detonation-proof",
    label: "Flame arrestor (fire resistant and detonation-proof)",
  },
  iso_burst_disc: { name: "ISO", label: "ISO burst disc" },
} as const satisfies Record<keyof typeof BUILTINS, Names>;
