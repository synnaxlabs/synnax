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

type Mode =
  | "copy"
  | "paste"
  | "clear"
  | "all"
  | "kind"
  | "menu"
  | "undo"
  | "redo"
  | "group"
  | "ungroup"
  | "default";

/** The shortcut that selects every node and edge. */
export const SELECT_ALL_TRIGGER: Triggers.Trigger = ["Control", "A"];
/** The shortcut that adds every node and edge of a kind in the selection. */
export const SELECT_KIND_TRIGGER: Triggers.Trigger = ["Control", "Alt", "A"];
// Shift+F10 and the Menu key open the context menu from the keyboard.
const MENU_TRIGGERS: Triggers.Trigger[] = [["Shift", "F10"], ["ContextMenu"]];

const CONFIG: Triggers.ModeConfig<Mode> = {
  defaultMode: "default",
  modes: {
    all: [SELECT_ALL_TRIGGER],
    kind: [SELECT_KIND_TRIGGER],
    menu: MENU_TRIGGERS,
    copy: [["Control", "C"]],
    paste: [["Control", "V"]],
    clear: [Triggers.ESCAPE],
    undo: [Triggers.UNDO],
    redo: [Triggers.REDO],
    group: [Triggers.GROUP],
    ungroup: [Triggers.UNGROUP],
    default: [],
  },
};

const FLATTENED_CONFIG = Triggers.flattenConfig(CONFIG);

const MUTATING_MODES = new Set<Mode>(["undo", "redo", "paste", "group", "ungroup"]);

export interface UseTriggersProps {
  onUndo?: () => void;
  onRedo?: () => void;
  onCopy?: (cursor: xy.XY) => void;
  onPaste?: (cursor: xy.XY) => void;
  onClearSelection?: () => void;
  onSelectAll?: () => void;
  onSelectKind?: () => void;
  onOpenMenu?: () => void;
  onGroup?: () => void;
  onUngroup?: () => void;
  enabled?: Triggers.Condition;
  /** Withholds the shortcuts that change the diagram. Copying and the selection
   * shortcuts stay live, so a read-only diagram is still navigable. Defaults to true.
   * */
  editable?: boolean;
}

export const useTriggers = ({
  onCopy,
  onPaste,
  onClearSelection: onClear,
  onSelectAll,
  onSelectKind,
  onOpenMenu,
  onUndo,
  onRedo,
  onGroup,
  onUngroup,
  enabled,
  editable = true,
}: UseTriggersProps) => {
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
      if (mode == "clear") return onClear?.();
      if (mode == "all") return onSelectAll?.();
      if (mode == "kind") return onSelectKind?.();
      if (mode == "menu") return onOpenMenu?.();
      if (mode == "group") return onGroup?.();
      if (mode == "ungroup") return onUngroup?.();
    },
  });
};
