// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { type border, box, dimensions, xy } from "@synnaxlabs/x";
import { memo, type ReactElement } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import type { Borders } from "@/table/borders";
import { Cell } from "@/table/cells";
import { DragOver, useDroppable } from "@/table/dragOver";
import { Indicator } from "@/table/indicator";
import { useCell, useDispatch } from "@/table/queries";
import { Selection } from "@/table/selection";
import { Shift } from "@/table/shift";

export interface RowProps extends Pick<Indicator.ItemProps, "itemKey" | "onMovePress"> {
  index: number;
  size: number;
  /** The x position of the row's first cell in the table. */
  x: number;
  /** The y position of the row in the table. */
  y: number;
  resourceKey: table.Key;
  cells: string[];
  columns: number[];
  editable: boolean;
  /** True when this is the table's bottom row. */
  last: boolean;
  /** The rounding of the corners of the table. */
  corners: Borders.Corners;
  /** The height that the line under each cell takes from it. */
  bottomInsets: number[];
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
    corners,
    bottomInsets,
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
    // Only the values are stable: each render of the table makes a new corners object.
    const { topLeft, topRight, bottomLeft, bottomRight } = corners;
    const top = index === 0;
    const borderRadii = cells.map((_, i): border.CrudeRadius | undefined => {
      const left = i === 0;
      const right = i === cells.length - 1;
      if ((!top && !last) || (!left && !right)) return undefined;
      return {
        topLeft: top && left ? topLeft : 0,
        topRight: top && right ? topRight : 0,
        bottomRight: last && right ? bottomRight : 0,
        bottomLeft: last && left ? bottomLeft : 0,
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
            bottomInset={bottomInsets[i]}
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
  bottomInset: number;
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
    bottomInset,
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
    const resolve = Color.useResolve();
    const b = box.construct(
      xy.construct({ x, y }),
      dimensions.construct(width, height),
    );
    const shift = { x: shiftX, y: shiftY };
    if (cell == null) return null;
    const { config, fillColor } = cell;
    const handleChange = (next: table.CellConfig) => {
      dispatch({
        key: resourceKey,
        actions: table.setChanged({ row, key: cellKey, base: config, next }),
      });
    };
    const Spec = Cell.resolveSpec(config.variant);
    const takesDrag = droppable && Cell.isDroppable(config.variant);
    return (
      <Shift value={shift}>
        <Spec.Cell
          cellKey={cellKey}
          box={b}
          borderRadius={borderRadius}
          fill={resolve(fillColor)}
          bottomInset={bottomInset}
          selected={selected}
          droppable={takesDrag}
          dragOver={takesDrag && dragOver}
          editable={editable}
          onSelect={onSelect}
          onChange={handleChange}
          {...config}
        />
      </Shift>
    );
  },
);
VariantCell.displayName = "VariantCell";
