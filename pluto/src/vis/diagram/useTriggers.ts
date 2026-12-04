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
import {
  DUPLICATE_TRIGGER,
  LOCK_TRIGGER,
  MENU_PRESS_TRIGGER,
  MENU_RELEASE_TRIGGER,
  SELECT_ALL_TRIGGER,
  SELECT_KIND_TRIGGER,
  SNAP_TRIGGER,
} from "@/vis/diagram/triggers";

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

// The modes that act only while the diagram has the focus.
const CANVAS_MODES = new Set<Mode>(["duplicate", "kind"]);

const MENU_TRIGGERS = [MENU_PRESS_TRIGGER, MENU_RELEASE_TRIGGER];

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
  /**
   * Opens the context menu, on a press of Shift+F10 or a release of the Menu key, in
   * edit and view mode. Called only while the diagram has the focus, so call the hook
   * inside it.
   */
  onMenuKey?: () => void;
  /** Turns off every key but the menu keys. */
  enabled?: Triggers.Condition;
  /** Withholds the shortcuts that change the diagram, and the snap shortcut. Copying
   * and the selection shortcuts stay live, so a read-only diagram is still navigable.
   * Defaults to true. */
  editable?: boolean;
}

/**
 * Binds the keys of a diagram. Duplicate, select same kind, and the menu keys act only
 * while the diagram has the focus. The other keys act anywhere in the focused tab.
 */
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
  onMenuKey,
  enabled,
  editable = true,
}: UseTriggersProps) => {
  const { hasFocus, snap, onSnapChange } = useContext();
  Triggers.use({
    triggers: FLATTENED_CONFIG,
    loose: true,
    enabled,
    callback: ({ triggers, cursor, stage, preventDefault }: Triggers.UseEvent) => {
      if (stage !== "start") return;
      const mode = Triggers.determineMode(CONFIG, triggers);
      if (!editable && MUTATING_MODES.has(mode)) return;
      if (CANVAS_MODES.has(mode) && !hasFocus()) return;
      if (mode == "undo") return onUndo?.();
      if (mode == "redo") return onRedo?.();
      if (mode == "copy") return onCopy?.(cursor);
      if (mode == "paste") return onPaste?.(cursor);
      if (mode == "duplicate") {
        if (onDuplicate == null) return;
        // A browser bookmarks the page on this key.
        preventDefault();
        return onDuplicate();
      }
      if (mode == "clear") return onClear?.();
      if (mode == "all") return onSelectAll?.();
      if (mode == "kind") return onSelectKind?.();
      if (mode == "group") return onGroup?.();
      if (mode == "ungroup") return onUngroup?.();
      if (mode == "lock") return onToggleLock?.();
      if (mode == "snap" && editable && snap != null)
        return onSnapChange({ ...snap, disabled: !snap.disabled });
    },
  });
  Triggers.use({
    triggers: MENU_TRIGGERS,
    // A quick second press is a double press, and opens the menu again.
    double: true,
    enabled: () => onMenuKey != null && hasFocus(),
    callback: ({ triggers, stage, preventDefault }: Triggers.UseEvent) => {
      // The webview would open its own menu too.
      preventDefault();
      const opensOn = Triggers.match([MENU_RELEASE_TRIGGER], triggers)
        ? "end"
        : "start";
      if (stage === opensOn) onMenuKey?.();
    },
  });
};
