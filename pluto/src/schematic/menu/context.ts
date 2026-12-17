// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import type { xy } from "@synnaxlabs/x";
import type { ReactNode } from "react";

/**
 * What a schematic menu acts on. A selection of symbols and lines together is
 * "symbols".
 */
export type Target = "symbol" | "symbols" | "group" | "line" | "lines" | "canvas";

/** The line that a person opened the menu on, and where. */
export interface Pointed {
  edge: string;
  /** client is where the person pressed, on the screen. */
  client: xy.XY;
  /** corner is the index of the corner they pressed, if any. */
  corner: number | null;
  /** copy is the drawn copy of the line's label they pressed, if any. */
  copy: number | null;
}

export interface ContextValue {
  /** Whether the schematic is in edit mode. */
  editable: boolean;
  target: Target;
  /**
   * The keys of what the menu acts on: the selection in edit mode, or the symbol under
   * the pointer in view mode.
   */
  keys: string[];
  pointed: Pointed | null;
  /** The node that the person opened the menu on, if any. */
  node: string | null;
  /** Replaces the selection. */
  select: (keys: string[]) => void;
  selectAll: () => void;
  /** Adds each symbol and line of a kind in the selection. */
  selectKind: () => void;
  cut: () => void;
  copy: () => void;
  paste: () => void;
  /** Copies the selection to its right, or repeats the last copy's move. */
  duplicate: () => void;
  group: () => void;
  ungroup: () => void;
  /** Deletes the selection. */
  remove: () => void;
  /**
   * Whether a lock holds each item the menu acts on in place. Copy, the symbol items,
   * and Unlock are the edits such a selection takes.
   */
  locked: boolean;
  /** Locks what the menu acts on, or unlocks it when all of it is locked. */
  toggleLock: () => void;
  /** Unlocks every locked symbol and group. */
  unlockAll: () => void;
}

const [Context, useContextBase] = context.create<ContextValue>({
  displayName: "Schematic.Menu.Context",
  providerName: "Schematic.Schematic",
});

export { Context };

/**
 * @returns what the open schematic menu acts on.
 * @throws if the caller renders outside the menu of a schematic.
 */
export const useContext = (): ContextValue => useContextBase("Schematic.Menu");

/** What a caller opens the menu of a schematic on. */
export interface OpenParams {
  /** keys is what the menu acts on. */
  keys: string[];
  /** at is where the menu opens, on the screen. */
  at: xy.XY;
  /** items go over the items of the menu, with a divider between. */
  items?: ReactNode;
}

const [OpenContext, useOpenContext] = context.create<(params: OpenParams) => void>({
  displayName: "Schematic.Menu.OpenContext",
  providerName: "Schematic.Schematic",
});

export { OpenContext };

/**
 * @returns a function that opens the menu of the schematic at a point, as a right-click
 * on the canvas does. Call it from a child of the schematic. It opens nothing when the
 * schematic has no menu.
 */
export const useOpen = (): ((params: OpenParams) => void) =>
  useOpenContext("Schematic.Menu.useOpen");
