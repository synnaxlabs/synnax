// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { PropsWithChildren, ReactElement } from "react";

import {
  CLEAR_SELECTION_COMMAND,
  DELETE_COMMAND,
  DUPLICATE_COMMAND,
  GROUP_COMMAND,
  SELECT_ALL_COMMAND,
  SELECT_KIND_COMMAND,
  TOGGLE_LOCK_COMMAND,
  TOGGLE_SNAP_COMMAND,
  UNGROUP_COMMAND,
  ZOOM_COMMANDS,
} from "@/vis/diagram/Commands";
import { Context, useContext } from "@/vis/diagram/Context";

export interface ModeProps extends PropsWithChildren {
  editable?: boolean;
}

/** Mode puts parts of a diagram in view mode, or in edit mode, without a diagram. */
export const Mode = ({ editable = false, children }: ModeProps): ReactElement => (
  <Context value={{ ...useContext(), editable }}>{children}</Context>
);

/** The keys of the diagram commands, as the Console binds them. */
export const BINDINGS: Record<string, string[]> = {
  [SELECT_ALL_COMMAND]: ["Mod+A"],
  [SELECT_KIND_COMMAND]: ["Mod+Alt+A"],
  [CLEAR_SELECTION_COMMAND]: ["Escape"],
  [DUPLICATE_COMMAND]: ["Mod+D"],
  [DELETE_COMMAND]: ["Backspace", "Delete"],
  [GROUP_COMMAND]: ["Mod+G"],
  [UNGROUP_COMMAND]: ["Mod+Shift+G"],
  [TOGGLE_LOCK_COMMAND]: ["Mod+Shift+L"],
  [TOGGLE_SNAP_COMMAND]: ["Mod+'"],
  [ZOOM_COMMANDS.in]: ["Mod+=", "Mod+Plus"],
  [ZOOM_COMMANDS.out]: ["Mod+-", "Mod+Shift+-"],
  [ZOOM_COMMANDS.fit]: ["Shift+1"],
  [ZOOM_COMMANDS.selection]: ["Shift+2"],
  [ZOOM_COMMANDS.actual]: ["Shift+0"],
};
