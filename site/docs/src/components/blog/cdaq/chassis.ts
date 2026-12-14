// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// The NI cDAQ-9185 in millimeters, from NI's dimension drawing. x runs right from the
// left edge, y runs back from the front face of an installed module, and z runs up from
// the bottom of the slot section.

export const WIDTH = 178.15;
export const HEIGHT = 88.1;
/** The back of the chassis, its mounting face. */
export const BACK = 93.2;

export interface Section {
  x0: number;
  x1: number;
  /** The front face of the section. */
  y: number;
  z0: number;
  z1: number;
}

/** The left strip with the LEDs, RESET, and the power plug. */
export const STRIP: Section = { x0: 0, x1: 28.9, y: 72.37, z0: 0.38, z1: 87.72 };
/** The network panel with the two RJ-45 ports. */
export const PANEL: Section = { x0: 28.9, x1: 73.01, y: 64.26, z0: 0.31, z1: 87.79 };
/** The slot section that holds the four modules. */
export const SLOTS: Section = { x0: 73.01, x1: WIDTH, y: 28.87, z0: 0, z1: HEIGHT };

/** The left edge of the module in each slot. */
export const MODULES = [77.08, 100.7, 124.32, 147.94];
/** The depth of a module body behind its front face. */
export const MODULE_DEPTH = 70.68;

/** The open front of the slot section. */
export const CAVITY = { x1: 169.71, z0: 4.39, z1: 83.71 };

/** The backplane connector bezel of each slot, centered on the slot. */
export const CONNECTOR = { width: 12.74, z0: 16.16, z1: 38.2 };
export const SLOT_CENTERS = [88.51, 112.13, 135.76, 159.38];

/** The front through holes for mounting screws, on the backplane. */
export const HOLES = [100.32, 147.57].map((x) => ({ x, z: 41.14, radius: 2.4 }));

export const LEDS = [78.26, 75.72, 73.18].map((z) => ({ x: 20.45, z, radius: 0.9 }));
export const RESET = { x: 10.72, z: 21.06, radius: 1.5 };
export const PFI = { x: 16.49, z: 40.68, radius: 3.89 };
/** The power plug, which stands 9.2 in front of the strip. */
export const POWER = { x0: 15.85, x1: 26.95, z0: 13.81, z1: 20.81, depth: 9.2 };

/** The two RJ-45 jacks, port 1 below port 2. */
export const JACKS = [0, 24.48].map((dz) => ({
  bezel: { x0: 42.36, x1: 59.12, z0: 8.93 + dz, z1: 26.2 + dz },
  opening: { x0: 44.48, x1: 57.02, z0: 12.67 + dz, z1: 20.73 + dz },
}));
