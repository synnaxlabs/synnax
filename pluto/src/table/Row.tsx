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

import { Color } from "@/color";
import { Aether } from "@/aether";
import { CSS } from "@/css";
import { table as aetherTable } from "@/table/aether";
import type { Borders } from "@/table/borders";
import { Cell } from "@/table/cells";
import { Indicator } from "@/table/indicator";
import { useCell, useDispatch } from "@/table/queries";
import { Selection } from "@/table/selection";
import { Shift } from "@/table/shift";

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
    onCellSelect,
    onMovePress,
    shift = 0,
    colShifts,
  }: RowProps): ReactElement => {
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
  column: string;
  cellKey: string;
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
// handler. It takes no position, so a resize renders only the cells of the row or column
// that it resizes. The table on the canvas places what the cell draws there.
// Selection is read via Selection.useIsMember so a cell re-renders only when its own
// selection flips, not on every selection event elsewhere in the table.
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
    editable,
    onSelect,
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
    const handleChange = (next: table.CellConfig) => {
      dispatch({
        key: resourceKey,
        actions: table.setChanged({ row, key: cellKey, base: config, next }),
      });
    };
    const Spec = Cell.resolveSpec(config.variant);
    return (
      <Aether.Composite path={path}>
        <Shift value={shift}>
          <Spec.Cell
            cellKey={cellKey}
            box={b}
            borderRadius={borderRadius}
            fill={resolve(fillColor)}
            bottomInset={bottomInset}
            selected={selected}
            editable={editable}
            onSelect={onSelect}
            onChange={handleChange}
            {...config}
          />
        </Shift>
      </Aether.Composite>
    );
  },
);
VariantCell.displayName = "VariantCell";
