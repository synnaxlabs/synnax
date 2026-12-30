// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, resource } from "@synnaxlabs/client";
import { List } from "@synnaxlabs/lyra/list";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Arc, type Flux } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";

import type { Tree } from "@/platform/tree";

export interface UseCreateFolderProps {
  /** The folder to create the new folder in. */
  parent: resource.ID;
  root: resource.ID;
  state: Tree.TreeState;
}

const beforeUpdate = async ({
  data,
}: Flux.BeforeUpdateParams<Arc.Folder.CreateParams>) => {
  if (data.key == null) throw new Error("a folder drafted in a tree needs a key");
  const [name, renamed] = await Text.asyncEdit(
    List.itemNameID(resource.idToString(arc.folder.resourceID(data.key))),
  );
  if (!renamed || name === "") return false;
  return { ...data, name };
};

/**
 * Returns a function that shows a draft folder under parent and creates the
 * folder once the user names it.
 */
export const useCreateFolder = ({
  parent,
  root,
  state: { addDraft, expand },
}: UseCreateFolderProps): (() => void) => {
  const handleError = Status.useErrorHandler();
  const { updateAsync } = Arc.Folder.useCreate({ beforeUpdate });
  return () => {
    const id = arc.folder.resourceID(uuid.create());
    const key = resource.idToString(id);
    const parentKey = resource.idToString(parent);
    if (!resource.idsEqual(parent, root)) expand(parentKey);
    const done = addDraft({ resource: { key, id, name: "" }, parent: parentKey });
    handleError(async () => {
      await updateAsync({ parent: parent.key, key: id.key, name: "" });
      done();
    }, "Failed to create folder");
  };
};
