// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type PropsWithChildren, type ReactElement, useEffect, useRef } from "react";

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
 * DragScope tells its listener when each drag of {@link useDrag},
 * {@link useVirtualDrag}, or {@link useDragReport} in its subtree starts and ends,
 * however long the drag pauses. Only the nearest scope hears a drag.
 */
export const DragScope = ({
  onStart,
  onEnd,
  children,
}: DragScopeProps): ReactElement => (
  <Context value={{ onStart, onEnd }}>{children}</Context>
);

/**
 * Reports a drag that another library runs, such as a resize handle, to the nearest
 * {@link DragScope}. A drag that started ends when onEnd runs or when the calling
 * component unmounts, because such a library can drop its listeners without an end.
 */
export const useDragReport = (): DragListener => {
  const listener = useDragListener();
  // The scope that heard the drag start also hears it end.
  const heard = useRef<DragListener | null>(null);
  useEffect(
    () => () => {
      heard.current?.onEnd();
      heard.current = null;
    },
    [],
  );
  return {
    onStart: () => {
      heard.current = listener;
      listener?.onStart();
    },
    onEnd: () => {
      heard.current?.onEnd();
      heard.current = null;
    },
  };
};
