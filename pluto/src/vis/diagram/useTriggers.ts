// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Triggers } from "@synnaxlabs/lyra/triggers";
import type { xy } from "@synnaxlabs/x";

import { useContext } from "@/vis/diagram/Context";

type Mode =
  | "copy"
  | "paste"
  | "duplicate"
  | "clear"
  | "all"
  | "kind"
  | "undo"
  | "redo"
  | "group"
  | "ungroup"
  | "snap"
  | "lock"
  | "default";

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

const CONFIG: Triggers.ModeConfig<Mode> = {
  defaultMode: "default",
  modes: {
    all: [SELECT_ALL_TRIGGER],
    kind: [SELECT_KIND_TRIGGER],
    copy: [["Control", "C"]],
    paste: [["Control", "V"]],
    duplicate: [DUPLICATE_TRIGGER],
    clear: [Triggers.ESCAPE],
    undo: [Triggers.UNDO],
    redo: [Triggers.REDO],
    group: [Triggers.GROUP],
    ungroup: [Triggers.UNGROUP],
    snap: [SNAP_TRIGGER],
    lock: [LOCK_TRIGGER],
    default: [],
  },
};

const FLATTENED_CONFIG = Triggers.flattenConfig(CONFIG);

const MUTATING_MODES = new Set<Mode>([
  "undo",
  "redo",
  "paste",
  "duplicate",
  "group",
  "ungroup",
  "lock",
]);

export interface UseTriggersProps {
  onUndo?: () => void;
  onRedo?: () => void;
  onCopy?: (cursor: xy.XY) => void;
  onPaste?: (cursor: xy.XY) => void;
  /** Called only while the diagram has the focus, so call the hook inside it. */
  onDuplicate?: () => void;
  onClearSelection?: () => void;
  onSelectAll?: () => void;
  /** Called only while the diagram has the focus, so call the hook inside it. */
  onSelectKind?: () => void;
  onGroup?: () => void;
  onUngroup?: () => void;
  /** Locks the selection, or unlocks it when all of it is locked. */
  onToggleLock?: () => void;
  enabled?: Triggers.Condition;
  /** Withholds the shortcuts that change the diagram, and the snap shortcut. Copying
   * and the selection shortcuts stay live, so a read-only diagram is still navigable.
   * Defaults to true. */
  editable?: boolean;
}

export const useTriggers = ({
  onCopy,
  onPaste,
  onDuplicate,
  onClearSelection: onClear,
  onSelectAll,
  onSelectKind,
  onUndo,
  onRedo,
  onGroup,
  onUngroup,
  onToggleLock,
  enabled,
  editable = true,
}: UseTriggersProps) => {
  const { hasFocus, snap, onSnapChange } = useContext();
  Triggers.use({
    triggers: FLATTENED_CONFIG,
    loose: true,
    enabled,
    callback: ({ triggers, cursor, stage }: Triggers.UseEvent) => {
      if (stage !== "start") return;
      const mode = Triggers.determineMode(CONFIG, triggers);
      if (!editable && MUTATING_MODES.has(mode)) return;
      if (mode == "undo") return onUndo?.();
      if (mode == "redo") return onRedo?.();
      if (mode == "copy") return onCopy?.(cursor);
      if (mode == "paste") return onPaste?.(cursor);
      if (mode == "duplicate") return hasFocus() ? onDuplicate?.() : undefined;
      if (mode == "clear") return onClear?.();
      if (mode == "all") return onSelectAll?.();
      if (mode == "kind") return hasFocus() ? onSelectKind?.() : undefined;
      if (mode == "group") return onGroup?.();
      if (mode == "ungroup") return onUngroup?.();
      if (mode == "lock") return onToggleLock?.();
      if (mode == "snap" && editable && snap != null)
        return onSnapChange({ ...snap, disabled: !snap.disabled });
    },
  });
};
