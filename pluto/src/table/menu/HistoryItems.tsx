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

import { useRedo, useUndo } from "@/table/dispatch";
import { useContext } from "@/table/menu/context";

/** Undo and Redo, in edit mode. Renders nothing otherwise. */
export const HistoryItems = (): ReactElement | null => {
  const { editable } = useContext();
  const { undo, canUndo } = useUndo();
  const { redo, canRedo } = useRedo();
  if (!editable) return null;
  return (
    <Menu.UndoRedoItems undo={undo} redo={redo} canUndo={canUndo} canRedo={canRedo} />
  );
};
