// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { actions, schematic } from "@synnaxlabs/client";
import { Cursor } from "@synnaxlabs/lyra/cursor";
import { type PropsWithChildren, type ReactElement, useRef } from "react";

import { useDispatch } from "@/schematic/queries";
import { useKey } from "@/schematic/Suspended";

/**
 * DragScope makes each drag in its subtree one undo step of the schematic, however long
 * the drag pauses. It hears the drags of {@link Cursor.useDrag} and
 * {@link Cursor.useVirtualDrag}, such as a number field's handle, and of symbol resize.
 */
export const DragScope = ({ children }: PropsWithChildren): ReactElement => {
  const key = useKey();
  const { beginTransaction } = useDispatch();
  const open = useRef<actions.Transaction<schematic.Action> | null>(null);
  const handleStart = (): void => {
    if (open.current == null) open.current = beginTransaction({ key });
  };
  const handleEnd = (): void => {
    const tx = open.current;
    open.current = null;
    void tx?.commit({ gathers: true });
  };
  return (
    <Cursor.DragScope onStart={handleStart} onEnd={handleEnd}>
      {children}
    </Cursor.DragScope>
  );
};
