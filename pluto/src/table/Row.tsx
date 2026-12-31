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
import { useSingleDispatch } from "@/table/dispatch";
import type { Frozen } from "@/table/frozen";
import { Indicator } from "@/table/indicator";
import { Merge } from "@/table/merge";
import { useRowCells } from "@/table/queries";
import { Selection } from "@/table/selection";

export interface RowProps extends Pick<
  Indicator.ItemProps,
  "itemKey" | "onMovePress" | "onResizeStart"
> {
  index: number;
  size: number;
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
  /** Where the row stays in view, if it does. */
  top?: number;
  /** Where each column stays in view, if it does. */
  lefts?: Frozen.Places;
  /** The cells that are part of a merged cell, when the row has any. */
  merged?: Merge.DrawnCells;
}

// A hook, so the radii stay the same objects while the row and its corners do.
const useRadii = (
  length: number,
  isFirst: boolean,
  isLast: boolean,
  { topLeft, topRight, bottomLeft, bottomRight }: Borders.Corners,
): Array<border.CrudeRadius | undefined> =>
  Array.from({ length }, (_, i) => {
    const left = i === 0;
    const right = i === length - 1;
    if ((!isFirst && !isLast) || (!left && !right)) return undefined;
    return {
      topLeft: isFirst && left ? topLeft : 0,
      topRight: isFirst && right ? topRight : 0,
      bottomRight: isLast && right ? bottomRight : 0,
      bottomLeft: isLast && left ? bottomLeft : 0,
    };
  });

export const Row = memo(
  ({
    index,
    itemKey,
    size,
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
    top: stay,
    lefts,
    merged,
  }: RowProps): ReactElement => {
    // Only the row reads the table. If each cell looked for itself, every change would
    // scan the whole row once for each of its cells.
    const cells = useRowCells({ row: itemKey }) ?? [];
    // The radii read only the length, so a changed cell does not render the corners.
    const borderRadii = useRadii(cells.length, index === 0, last, corners);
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
            stay={stay}
          />
        )}
        {cells.map(({ key, config, fillColor, align }, i) => {
          const drawn = merged?.get(key);
          const place = {
            cellKey: key,
            width: columns[i].size,
            height: size,
            borderRadius: borderRadii[i],
            shiftX: colShifts?.[i] ?? 0,
            shiftY: shift,
            left: lefts?.[i],
            top: stay,
          };
          if (drawn != null && drawn.content == null)
            return <CoveredCell key={key} fillColor={drawn.fillColor} {...place} />;
          return (
            <VariantCell
              key={key}
              row={itemKey}
              column={columns[i].key}
              config={config}
              fillColor={fillColor}
              align={align}
              bottomInset={bottomInsets[i]}
              merged={drawn?.content}
              {...place}
            />
          );
        })}
      </tr>
    );
  },
);
Row.displayName = "Row";

interface CoveredCellProps extends Pick<table.Cell, "fillColor"> {
  cellKey: string;
  width: number;
  height: number;
  borderRadius?: border.CrudeRadius;
  shiftX: number;
  shiftY: number;
  left?: number;
  top?: number;
}

// CoveredCell renders the <td> of a cell that a merged cell covers. It shows only a
// part of the fill and of the selection.
const CoveredCell = memo(
  ({
    cellKey,
    fillColor,
    width,
    height,
    borderRadius,
    shiftX,
    shiftY,
    left,
    top,
  }: CoveredCellProps): ReactElement => {
    const selected = Selection.useIsMember(cellKey);
    const [fill] = Color.useValues([fillColor]);
    return (
      <Cell.Cell
        cellKey={cellKey}
        box={box.construct(xy.ZERO, { width, height })}
        borderRadius={borderRadius}
        fill={fill}
        shift={{ x: shiftX, y: shiftY }}
        left={left}
        top={top}
        selected={selected}
      />
    );
  },
);
CoveredCell.displayName = "CoveredCell";

interface VariantCellProps
  extends CoveredCellProps, Pick<table.Cell, "config" | "fillColor" | "align"> {
  row: string;
  column: string;
  bottomInset: number;
  /** The place of the content, when the cell is the first one of a merged cell. */
  merged?: Merge.Content;
}

// VariantCell renders the <td> of a cell, and in it the content of its variant. It
// takes no position, so a resize renders only the cells of its row or column: the table
// on the canvas places what they draw. Its content does not know if the cell is
// selected, so a selection renders only the <td> of the cells that it changes.
const VariantCell = memo(
  ({
    row,
    column,
    cellKey,
    config,
    fillColor,
    align,
    width,
    height,
    borderRadius,
    bottomInset,
    shiftX,
    shiftY,
    left,
    top,
    merged,
  }: VariantCellProps): ReactElement => {
    const selected = Selection.useIsMember(cellKey);
    const dispatch = useSingleDispatch();
    const [fill] = Color.useValues([fillColor]);
    const { path } = Aether.useUnidirectional({
      aetherKey: cellKey,
      type: aetherTable.Cell.TYPE,
      schema: aetherTable.Cell.stateZ,
      state: {
        row,
        column,
        lastRow: merged?.last.row,
        lastColumn: merged?.last.column,
      },
    });
    const area = Merge.useArea(merged);
    const own = box.construct(xy.ZERO, { width, height });
    const b = area == null ? own : box.construct(xy.ZERO, area);
    const shift = { x: shiftX, y: shiftY };
    const handleChange = (next: table.CellConfig) => {
      dispatch(table.setChanged({ row, key: cellKey, base: config, next }));
    };
    const Spec = Cell.resolveSpec(config.variant);
    return (
      <Cell.Cell
        cellKey={cellKey}
        box={own}
        borderRadius={borderRadius}
        fill={fill}
        shift={shift}
        left={left}
        top={top}
        merged={merged == null || area == null ? undefined : { ...merged, area }}
        selected={selected}
      >
        <Aether.Composite path={path}>
          <Spec.Content
            cellKey={cellKey}
            box={b}
            borderRadius={merged?.borderRadius ?? borderRadius}
            fill={fill}
            align={align}
            bottomInset={merged?.bottomInset ?? bottomInset}
            onChange={handleChange}
            {...config}
          />
        </Aether.Composite>
      </Cell.Cell>
    );
  },
);
VariantCell.displayName = "VariantCell";
