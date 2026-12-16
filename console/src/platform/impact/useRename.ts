// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type impact, resource } from "@synnaxlabs/client";
import { List } from "@synnaxlabs/lyra/list";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";

import { useDialog } from "@/platform/impact/Dialog";
import type { Tree } from "@/platform/tree";

/** The inputs of an in-place rename through the change dialog. */
export interface RenameParams {
  /** resource is the tree item to rename. */
  resource: Tree.Resource;
  /** changeOf returns the change that gives the resource name. */
  changeOf: (name: string) => impact.Change;
}

/**
 * Returns a function that renames a tree item in place through the change dialog. The
 * item's name turns editable, and the committed name goes to the dialog, which applies
 * the change at once when it touches nothing else. A cancel shows the old name again.
 */
export const useRename = (): ((params: RenameParams) => void) => {
  const plan = useDialog();
  const handleError = Status.useErrorHandler();
  return ({ resource: { id, name }, changeOf }) =>
    handleError(async () => {
      const nameID = List.itemNameID(resource.idToString(id));
      const [next, renamed] = await Text.asyncEdit(nameID);
      if (!renamed) return;
      const applied = await plan({ change: changeOf(next), names: [name] });
      if (applied == null) Text.revert(nameID, next);
    }, `Failed to rename ${name}`);
};
