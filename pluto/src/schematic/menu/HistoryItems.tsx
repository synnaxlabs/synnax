// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu } from "@synnaxlabs/lyra/menu";
import type { ReactElement } from "react";

import { useContext } from "@/schematic/menu/context";
import { useRedo, useUndo } from "@/schematic/queries";

/** Undo and Redo, for the canvas in edit mode. Renders nothing otherwise. */
export const HistoryItems = (): ReactElement | null => {
  const { editable, target } = useContext();
  const { undo, canUndo } = useUndo();
  const { redo, canRedo } = useRedo();
  if (!editable || target !== "canvas") return null;
  return (
    <Menu.UndoRedoItems undo={undo} redo={redo} canUndo={canUndo} canRedo={canRedo} />
  );
};
