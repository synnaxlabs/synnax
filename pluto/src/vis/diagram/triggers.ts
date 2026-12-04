// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Triggers } from "@synnaxlabs/lyra/triggers";

import type { View } from "@/vis/diagram/view";

/** The shortcut that selects every node and edge. */
export const SELECT_ALL_TRIGGER: Triggers.Trigger = ["Control", "A"];
/** The shortcut that adds every node and edge of a kind in the selection. */
export const SELECT_KIND_TRIGGER: Triggers.Trigger = ["Control", "Alt", "A"];
/** The shortcut that duplicates the selection. */
export const DUPLICATE_TRIGGER: Triggers.Trigger = ["Control", "D"];
/** The shortcut that turns snapping on or off. */
export const SNAP_TRIGGER: Triggers.Trigger = ["Control", "Quote"];
/** The shortcut that locks the selection, or unlocks it when all of it is locked. */
export const LOCK_TRIGGER: Triggers.Trigger = ["Control", "Shift", "L"];
/** Opens the context menu on a press, as in a browser. */
export const MENU_PRESS_TRIGGER: Triggers.Trigger = ["Shift", "F10"];
/** Opens the context menu on a release, as the Menu key does on Windows. */
export const MENU_RELEASE_TRIGGER: Triggers.Trigger = ["ContextMenu"];

/**
 * The keys of each zoom command. Menus show the first. As in a browser, Shift with = or
 * - zooms too, so Control and + zooms in.
 */
export const ZOOM_TRIGGERS: Record<View.ZoomCommand, Triggers.Trigger[]> = {
  in: [
    ["Control", "Equal"],
    ["Control", "Shift", "Equal"],
  ],
  out: [
    ["Control", "Minus"],
    ["Control", "Shift", "Minus"],
  ],
  fit: [["Shift", "1"]],
  selection: [["Shift", "2"]],
  actual: [["Shift", "0"]],
};

/** The keys that delete the selection. Menus show the first. */
export const DELETE_KEYS: Triggers.Key[] = ["Backspace", "Delete"];
/**
 * The keys that turn a click into a toggle of that element in the selection. Command
 * (Control) is not one of these keys: held during a drag, it inverts snapping.
 */
export const MULTI_SELECT_KEYS: Triggers.Key[] = ["Shift"];
