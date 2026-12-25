// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { Theming } from "@synnaxlabs/lyra/theming";
import { type border, box, dimensions, xy } from "@synnaxlabs/x";
import { memo, type ReactElement } from "react";

import { CSS } from "@/css";
import { Cell } from "@/table/cells";
import { DragOver, useDroppable } from "@/table/dragOver";
import { Indicator } from "@/table/indicator";
import { useCell, useDispatch } from "@/table/queries";
import { Selection } from "@/table/selection";
import { Shift } from "@/table/shift";

export interface RowProps extends Pick<Indicator.ItemProps, "itemKey" | "onMovePress"> {
  index: number;
  size: number;
  /** Canvas x coordinate of the row's first cell. */
  x: number;
  /** Canvas y coordinate of the row. */
  y: number;
  resourceKey: table.Key;
  cells: string[];
  columns: number[];
  editable: boolean;
  /** True when this is the table's bottom row. */
  last: boolean;
  showIndicator?: boolean;
  onResize: (size: number, key: string) => void;
  onSelect: (index: number, ev: React.MouseEvent) => void;
  onCellSelect: (cellKey: string, ev: React.MouseEvent) => void;
  /** How far the row slides while a move previews where it lands. */
  shift?: number;
  /** How far each column slides while a move previews where it lands. */
  colShifts?: number[];
}

export const Row = memo(
  ({
    index,
    itemKey,
    size,
    x,
    y,
    resourceKey,
    cells,
    columns,
    editable,
    last,
    showIndicator = true,
    onResize,
    onSelect,
    onCellSelect,
    onMovePress,
    shift = 0,
    colShifts,
  }: RowProps): ReactElement => {
    const cellXs: number[] = [];
    let xCursor = x;
    for (let i = 0; i < cells.length; i++) {
      cellXs.push(xCursor);
      xCursor += columns[i];
    }
    const theme = Theming.use();
    // Table.css rounds the table's outer corners on the corner <td> by
    // --pluto-border-radius-small, but a cell that draws a sparkline to its edge
    // squares them off unless it knows the radius, so both sides read the same theme
    // step. The indicators occupy the first row and column when shown, so a data cell
    // only reaches the top and left edges without them.
    const r = theme.sizes.border.radius.small * theme.sizes.base;
    const top = index === 0 && !showIndicator;
    const borderRadii = cells.map((_, i): border.CrudeRadius | undefined => {
      const left = i === 0 && !showIndicator;
      const right = i === cells.length - 1;
      const topLeft = top && left;
      const topRight = top && right;
      const bottomRight = last && right;
      const bottomLeft = last && left;
      if (!topLeft && !topRight && !bottomRight && !bottomLeft) return undefined;
      return {
        topLeft: topLeft ? r : 0,
        topRight: topRight ? r : 0,
        bottomRight: bottomRight ? r : 0,
        bottomLeft: bottomLeft ? r : 0,
      };
    });
    return (
      <tr className={CSS.cls(CSS.BE("table", "row"))}>
        {showIndicator && (
          <Indicator.Item
            direction="y"
            index={index}
            itemKey={itemKey}
            value={size}
            editable={editable}
            onChange={onResize}
            onSelect={onSelect}
            onMovePress={onMovePress}
            shift={shift}
          />
        )}
        {cells.map((cellKey, i) => (
          <VariantCell
            key={cellKey}
            resourceKey={resourceKey}
            row={itemKey}
            cellKey={cellKey}
            x={cellXs[i]}
            y={y}
            width={columns[i]}
            height={size}
            borderRadius={borderRadii[i]}
            editable={editable}
            onSelect={onCellSelect}
            shiftX={colShifts?.[i] ?? 0}
            shiftY={shift}
          />
        ))}
      </tr>
    );
  },
);
Row.displayName = "Row";

interface VariantCellProps {
  resourceKey: table.Key;
  row: string;
  cellKey: string;
  x: number;
  y: number;
  width: number;
  height: number;
  borderRadius?: border.CrudeRadius;
  editable: boolean;
  onSelect: (cellKey: string, ev: React.MouseEvent) => void;
  shiftX: number;
  shiftY: number;
}

// VariantCell is the bridge between the connected Table and the per-variant cell
// components in @/table/cells. The variant component renders its own <td> (via the Cell
// primitive); VariantCell wires it to Flux state and a dispatch-backed onChange
// handler. It takes x/y/width/height as primitives (not a Box) so the memo barrier
// compares stable scalars; the Box is constructed once per geometry change inside.
// Selection is read via Selection.useIsMember so a cell re-renders only when its own
// selection flips, not on every selection event elsewhere in the table.
const VariantCell = memo(
  ({
    resourceKey,
    row,
    cellKey,
    x,
    y,
    width,
    height,
    borderRadius,
    editable,
    onSelect,
    shiftX,
    shiftY,
  }: VariantCellProps): ReactElement | null => {
    const cell = useCell({ key: resourceKey, row, cellKey });
    const selected = Selection.useIsMember(cellKey);
    const droppable = useDroppable();
    const dragOver = DragOver.useIsMember(cellKey);
    const { dispatch } = useDispatch();
    const b = box.construct(
      xy.construct({ x, y }),
      dimensions.construct(width, height),
    );
    const shift = { x: shiftX, y: shiftY };
    if (cell == null) return null;
    const handleChange = (next: table.CellConfig) => {
      dispatch({
        key: resourceKey,
        actions: table.setChanged({ row, key: cellKey, base: cell, next }),
      });
    };
    const Spec = Cell.resolveSpec(cell.variant);
    const takesDrag = droppable && Cell.isDroppable(cell.variant);
    return (
      <Shift value={shift}>
        <Spec.Cell
          cellKey={cellKey}
          box={b}
          borderRadius={borderRadius}
          selected={selected}
          droppable={takesDrag}
          dragOver={takesDrag && dragOver}
          editable={editable}
          onSelect={onSelect}
          onChange={handleChange}
          {...cell}
        />
      </Shift>
    );
  },
);
VariantCell.displayName = "VariantCell";
