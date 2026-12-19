// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { CSS } from "@/css";
import { transform, useShift } from "@/table/shift";

export interface CellProps extends React.ComponentPropsWithRef<"td"> {
  selected?: boolean;
  // height is the row's stored size in px, applied to the <td> with
  // box-sizing: border-box so the bottom border is absorbed rather than
  // added. Otherwise rows render 1px taller than rowYCursor advances and the
  // canvas value drifts upward down the table.
  height: number;
  /** Whether the table can take the current drag. */
  droppable?: boolean;
  /** Whether a drag that the table can drop is over the cell. */
  dragOver?: boolean;
}

// Cell is the primitive <td> wrapper that gives cell variants consistent
// styling and selection visuals.
export const Cell = ({
  ref,
  children,
  className,
  selected = false,
  height,
  droppable = false,
  dragOver = false,
  style,
  ...rest
}: CellProps): ReactElement => {
  const shift = useShift();
  const mergedStyle = { ...style, height, transform: transform(shift) };
  return (
    <td
      ref={ref}
      {...rest}
      data-droppable={droppable || undefined}
      data-drag-over={dragOver || undefined}
      style={mergedStyle}
      className={CSS.cls(CSS.BE("table", "cell"), CSS.selected(selected), className)}
    >
      <div className={CSS.BEM("table", "cell", "content")}>{children}</div>
    </td>
  );
};
