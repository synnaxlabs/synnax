// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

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
    selection: { ids, rootID, parentID },
    state: { shape },
  } = props;
  const createFromSelection = useCreateFromSelection();
  return (
    <ContextMenuItem
      ids={ids}
      shape={shape}
      rootID={rootID}
      parentID={parentID}
      onClick={() => createFromSelection(props)}
    />
  );
};
