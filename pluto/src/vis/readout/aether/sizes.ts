// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { math } from "@synnaxlabs/x";

import type { text } from "@/text/aether";

/** The font size of the units beside a number, from the font size of the number. */
const UNITS = [
  [12, 11],
  [14, 13],
  [16, 14],
  [21, 16],
  [27, 21],
  [33, 27],
] as const;

/** @returns how the units beside a number of the font size draw. */
export const unitsLook = (fontSize: number): text.Look => ({
  size: Math.round(math.interpolate(UNITS, fontSize)),
  weight: 400,
});
