// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, resource } from "@synnaxlabs/client";
import type { ReactElement } from "react";

import { ContextMenuItem } from "@/platform/group/ContextMenuItem";
import { useCreateFromSelection } from "@/platform/group/useCreateFromSelection";
import type { Tree } from "@/platform/tree";

/**
 * The Group selection item of a tree menu, which moves the selection into a new group.
 * It is absent where the selection cannot be grouped.
 */
export const CreateFromSelectionItem = (
  props: Tree.ContextMenuProps,
): ReactElement | null => {
  const {
    selection: { ids, rootID, ancestorID, top, topAncestors },
    state: { shape },
  } = props;
  const createFromSelection = useCreateFromSelection();
  // The new group sits under the nearest common ancestor, so the Core must take each
  // top item there, such as a device only under its own rack.
  const above = topAncestors[0] ?? [];
  const index = above.findIndex((id) => resource.idsEqual(id, ancestorID));
  const movable = group.canMove({
    root: rootID,
    destination: ancestorID,
    ancestors: index === -1 ? [] : above.slice(index + 1),
    moved: top.map((id, i) => ({ id, ancestors: topAncestors[i] })),
  });
  if (!movable) return null;
  return (
    <ContextMenuItem
      ids={ids}
      shape={shape}
      rootID={rootID}
      onClick={() => createFromSelection(props)}
    />
  );
};
