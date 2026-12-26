// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu } from "@synnaxlabs/lyra/menu";
import { border, box, color } from "@synnaxlabs/x";
import type { CSSProperties, PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/css";
import { transform, useShift } from "@/table/shift";

export interface CellProps extends PropsWithChildren {
  cellKey: string;
  /** The stored size of the cell, and its place in the table. */
  box: box.Box;
  /** Rounding of the corners in px. */
  borderRadius?: border.CrudeRadius;
  /** The color behind the content. */
  fill?: color.Color;
  selected: boolean;
  /** Whether the cell can take the current drag. */
  droppable?: boolean;
  /** Whether a drag that the cell can take is over it. */
  dragOver?: boolean;
  onSelect: (key: string, ev: React.MouseEvent) => void;
  style?: CSSProperties;
  className?: string;
}

const cssRadius = (radius?: border.CrudeRadius): string | undefined => {
  if (radius == null) return undefined;
  const { topLeft, topRight, bottomRight, bottomLeft } = border.constructRadius(radius);
  return [topLeft, topRight, bottomRight, bottomLeft]
    .map(({ x }) => `${x}px`)
    .join(" ");
};

/** Cell is the <td> of every cell variant. A click or a context menu selects it. */
export const Cell = ({
  cellKey,
  box: b,
  borderRadius,
  fill,
  selected,
  droppable = false,
  dragOver = false,
  onSelect,
  style,
  className,
  children,
}: CellProps): ReactElement => {
  const shift = useShift();
  const handleSelect = (e: React.MouseEvent) => onSelect(cellKey, e);
  // The canvas draws into the box, so the <td> takes the stored size, not the size of
  // its content: with hidden indicators, the first data row sets the width of each
  // column.
  const cellStyle = {
    ...style,
    borderRadius: cssRadius(borderRadius),
    backgroundColor: color.cssString(fill),
    width: box.width(b),
    height: box.height(b),
    transform: transform(shift),
  };
  return (
    <td
      id={cellKey}
      data-droppable={droppable || undefined}
      data-drag-over={dragOver || undefined}
      onClick={handleSelect}
      onContextMenu={handleSelect}
      style={cellStyle}
      className={CSS.cls(
        CSS.BE("table", "cell"),
        CSS.selected(selected),
        Menu.CONTEXT_TARGET,
        selected && Menu.CONTEXT_SELECTED,
        className,
      )}
    >
      <div className={CSS.BEM("table", "cell", "content")}>{children}</div>
    </td>
  );
};
