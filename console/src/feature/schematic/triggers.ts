// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Triggers } from "@synnaxlabs/lyra/triggers";

import type { CanvasCommand } from "@/feature/schematic/arrange";

/**
 * The keys that copy and paste properties. The canvas binds them, and the menu shows
 * them.
 */
export const PROPERTIES_TRIGGERS = {
  copy: ["Control", "Alt", "C"],
  paste: ["Control", "Alt", "V"],
} satisfies Record<string, Triggers.Trigger>;

/** The keys of the arrange commands. The canvas binds them, and the menu shows them. */
export const ARRANGE_TRIGGERS = {
  rotateRight: ["R"],
  rotateLeft: ["Shift", "R"],
  alignLeft: ["Alt", "A"],
  alignCenter: ["Alt", "H"],
  alignRight: ["Alt", "D"],
  alignTop: ["Alt", "W"],
  alignMiddle: ["Alt", "V"],
  alignBottom: ["Alt", "S"],
  spaceAcross: ["Alt", "Shift", "H"],
  spaceDown: ["Alt", "Shift", "V"],
  flipHorizontal: ["Shift", "H"],
  flipVertical: ["Shift", "V"],
  bringToFront: ["BracketRight"],
  bringForward: ["Alt", "BracketRight"],
  sendBackward: ["Alt", "BracketLeft"],
  sendToBack: ["BracketLeft"],
} satisfies Partial<Record<CanvasCommand, Triggers.Trigger>>;
