// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { type border, box, xy } from "@synnaxlabs/x";
import { memo, type ReactElement } from "react";

import { Aether } from "@/aether";
import { Color } from "@/color";
import { CSS } from "@/css";
import { table as aetherTable } from "@/table/aether";
import type { Borders } from "@/table/borders";
import { Cell } from "@/table/cells";
import { Indicator } from "@/table/indicator";
import { useCell, useDispatch } from "@/table/queries";
import { Selection } from "@/table/selection";

export interface RowProps extends Pick<
  Indicator.ItemProps,
  "itemKey" | "onMovePress" | "onResizeStart"
> {
  index: number;
  size: number;
  resourceKey: table.Key;
  cells: string[];
  columns: table.Column[];
  editable: boolean;
  /** True when the row holds a selected cell. */
  selected: boolean;
  /** True when this is the table's bottom row. */
  last: boolean;
  /** The rounding of the corners of the table. */
  corners: Borders.Corners;
  /** The height that the line under each cell takes from it. */
  bottomInsets: number[];
  showIndicator?: boolean;
  onSelect: (index: number, ev: React.MouseEvent) => void;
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
    resourceKey,
    cells,
    columns,
    editable,
    selected,
    last,
    corners,
    bottomInsets,
    showIndicator = true,
    onResizeStart,
    onSelect,
    onMovePress,
    shift = 0,
    colShifts,
  }: RowProps): ReactElement => {
    const { topLeft, topRight, bottomLeft, bottomRight } = corners;
    const top = index === 0;
    // A new size of one row gives every row a new list of cells. The radii read only
    // its length, so the corner cells do not render.
    const { length } = cells;
    const borderRadii = Array.from({ length }, (_, i) => {
      const left = i === 0;
      const right = i === length - 1;
      if ((!top && !last) || (!left && !right)) return undefined;
      return {
        topLeft: top && left ? topLeft : 0,
        topRight: top && right ? topRight : 0,
        bottomRight: last && right ? bottomRight : 0,
        bottomLeft: last && left ? bottomLeft : 0,
      };
    });
    return (
      <tr className={CSS.BE("table", "row")}>
        {showIndicator && (
          <Indicator.Item
            direction="y"
            index={index}
            itemKey={itemKey}
            value={size}
            selected={selected}
            editable={editable}
            onResizeStart={onResizeStart}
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
            column={columns[i].key}
            cellKey={cellKey}
            width={columns[i].size}
            height={size}
            borderRadius={borderRadii[i]}
            bottomInset={bottomInsets[i]}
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
  column: string;
  cellKey: string;
  width: number;
  height: number;
  borderRadius?: border.CrudeRadius;
  bottomInset: number;
  shiftX: number;
  shiftY: number;
}

// VariantCell renders the <td> of a cell, and in it the content of its variant. It
// takes no position, so a resize renders only the cells of its row or column: the table
// on the canvas places what they draw. Its content does not know if the cell is
// selected, so a selection renders only the <td> of the cells that it changes.
const VariantCell = memo(
  ({
    resourceKey,
    row,
    column,
    cellKey,
    width,
    height,
    borderRadius,
    bottomInset,
    shiftX,
    shiftY,
  }: VariantCellProps): ReactElement | null => {
    const cell = useCell({ key: resourceKey, row, cellKey });
    const selected = Selection.useIsMember(cellKey);
    const { dispatch } = useDispatch();
    const resolve = Color.useResolve();
    const { path } = Aether.useUnidirectional({
      aetherKey: cellKey,
      type: aetherTable.Cell.TYPE,
      schema: aetherTable.Cell.stateZ,
      state: { row, column },
    });
    const b = box.construct(xy.ZERO, { width, height });
    const shift = { x: shiftX, y: shiftY };
    if (cell == null) return null;
    const { config, fillColor } = cell;
    const fill = resolve(fillColor);
    const handleChange = (next: table.CellConfig) => {
      dispatch({
        key: resourceKey,
        actions: table.setChanged({ row, key: cellKey, base: config, next }),
      });
    };
    const Spec = Cell.resolveSpec(config.variant);
    return (
      <Cell.Cell
        cellKey={cellKey}
        box={b}
        borderRadius={borderRadius}
        fill={fill}
        shift={shift}
        selected={selected}
      >
        <Aether.Composite path={path}>
          <Spec.Content
            cellKey={cellKey}
            box={b}
            borderRadius={borderRadius}
            fill={fill}
            bottomInset={bottomInset}
            onChange={handleChange}
            {...config}
          />
        </Aether.Composite>
      </Cell.Cell>
    );
  },
);
VariantCell.displayName = "VariantCell";
