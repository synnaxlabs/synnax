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

/** DEFINITIONS holds each safety symbol by its name. A part keeps the handle keys it
 * had before it was redrawn, so stored pipes stay on their handles. */
export const DEFINITIONS: Record<string, Custom.Definition> = {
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
};
