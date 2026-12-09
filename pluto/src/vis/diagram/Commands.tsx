// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import type { ReactElement, ReactNode } from "react";

import { useContext } from "@/vis/diagram/Context";
import type { View } from "@/vis/diagram/view";

/** Selects every node and edge. */
export const SELECT_ALL_COMMAND = "diagram_select_all";
/** Adds every node and edge of a kind in the selection. */
export const SELECT_KIND_COMMAND = "diagram_select_kind";
/** Clears the selection. */
export const CLEAR_SELECTION_COMMAND = "diagram_clear_selection";
/** Copies the selection and pastes the copy beside it. */
export const DUPLICATE_COMMAND = "diagram_duplicate";
/** Deletes the selection. */
export const DELETE_COMMAND = "diagram_delete";
/** Groups the selection. */
export const GROUP_COMMAND = "diagram_group";
/** Ungroups the selected groups. */
export const UNGROUP_COMMAND = "diagram_ungroup";
/** Locks the selection, or unlocks it when all of it is locked. */
export const TOGGLE_LOCK_COMMAND = "diagram_toggle_lock";
/** Turns snapping on or off. */
export const TOGGLE_SNAP_COMMAND = "diagram_toggle_snap";
/** The command of each zoom. */
export const ZOOM_COMMANDS: Record<View.ZoomCommand, string> = {
  in: "diagram_zoom_in",
  out: "diagram_zoom_out",
  fit: "diagram_zoom_fit",
  selection: "diagram_zoom_selection",
  actual: "diagram_zoom_actual",
};

export interface CommandsProps {
  onUndo?: () => void;
  onRedo?: () => void;
  /**
   * Clears the selection. Pass it only while something is selected, so Escape goes on
   * to the next area, such as the one that leaves the full-window view.
   */
  onClearSelection?: () => void;
  onSelectAll?: () => void;
  onSelectKind?: () => void;
  onDuplicate?: () => void;
  onGroup?: () => void;
  onUngroup?: () => void;
  onToggleLock?: () => void;
  /**
   * Withholds every command while false, since a diagram in view mode has no selection
   * to act on. Defaults to true.
   */
  editable?: boolean;
}

const provide = (command: string, onRun: (() => void) | undefined): ReactNode =>
  onRun != null && <Shortcut.Handler key={command} command={command} onRun={onRun} />;

/**
 * Provides the commands of a diagram that its owner runs, each only when its handler is
 * set. The keys of select kind and duplicate act only while the diagram has the focus,
 * as the diagram's zoom and delete keys do. Render it inside the diagram.
 */
export const Commands = ({
  onUndo,
  onRedo,
  onClearSelection,
  onSelectAll,
  onSelectKind,
  onDuplicate,
  onGroup,
  onUngroup,
  onToggleLock,
  editable = true,
}: CommandsProps): ReactElement | null => {
  const { hasFocus } = useContext();
  if (!editable) return null;
  return (
    <>
      {provide(SELECT_ALL_COMMAND, onSelectAll)}
      {provide(CLEAR_SELECTION_COMMAND, onClearSelection)}
      {provide(Shortcut.UNDO_COMMAND, onUndo)}
      {provide(Shortcut.REDO_COMMAND, onRedo)}
      {provide(GROUP_COMMAND, onGroup)}
      {provide(UNGROUP_COMMAND, onUngroup)}
      {provide(TOGGLE_LOCK_COMMAND, onToggleLock)}
      <Shortcut.Area active keysActive={hasFocus}>
        {provide(SELECT_KIND_COMMAND, onSelectKind)}
        {provide(DUPLICATE_COMMAND, onDuplicate)}
      </Shortcut.Area>
    </>
  );
};
