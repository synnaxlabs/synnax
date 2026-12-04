// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { PropsWithChildren, ReactElement } from "react";

import { context } from "@/context";

/** Hears each drag that a control inside a {@link DragScope} makes. */
export interface DragListener {
  /** Called as a drag starts. */
  onStart: () => void;
  /** Called once for each drag that started, as it ends or its control unmounts. */
  onEnd: () => void;
}

const [Context, useDragListener] = context.create<DragListener | null>({
  defaultValue: null,
  displayName: "Cursor.DragScope",
});
export { useDragListener };

/** Props for {@link DragScope}. */
export interface DragScopeProps extends PropsWithChildren, DragListener {}

/**
 * DragScope tells its listener when each drag of {@link useDrag} or
 * {@link useVirtualDrag} in its subtree starts and ends, however long the drag pauses.
 * Only the nearest scope hears a drag.
 */
export const DragScope = ({
  onStart,
  onEnd,
  children,
}: DragScopeProps): ReactElement => (
  <Context value={{ onStart, onEnd }}>{children}</Context>
);
