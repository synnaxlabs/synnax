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
import type { Frozen } from "@/table/frozen";
import { Indicator } from "@/table/indicator";
import { useRowCells, useSingleDispatch } from "@/table/queries";
import { Selection } from "@/table/selection";
import type { Lane } from "@/table/window";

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
  /** The columns that are on the page. All of them when absent. */
  lanes?: Lane[];
  /** Whether only the kept cells of the row are on the page. */
  isKept?: boolean;
  /** The indices of the cells that are on the page wherever they are. */
  kept?: ReadonlySet<number>;
  /** Where the row stays in view, if it does. */
  top?: number;
  /** Where each column stays in view, if it does. */
  lefts?: Frozen.Places;
}

type Part = { index: number } | { span: number };

const allOf = (length: number): Part[] =>
  Array.from({ length }, (_, index) => ({ index }));

// The cells of a row that are on the page, with one gap for each run of the others.
const partsOf = (
  lanes: Lane[],
  kept: ReadonlySet<number>,
  isKept: boolean,
  leading: number,
): Part[] => {
  const parts: Part[] = leading > 0 ? [{ span: leading }] : [];
  for (const { kind, index } of lanes) {
    const last = parts.at(-1);
    const isOn = (kind === "shown" && !isKept) || (kind !== "gap" && kept.has(index));
    if (isOn) parts.push({ index });
    else if (last != null && "span" in last) last.span++;
    else parts.push({ span: 1 });
  }
  return parts;
};

const NONE: ReadonlySet<number> = new Set();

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
    lanes,
    isKept = false,
    kept = NONE,
    top: stay,
    lefts,
  }: RowProps): ReactElement => {
    const top = index === 0;
    // Only the row reads the table. If each cell looked for itself, every change would
    // scan the whole row once for each of its cells.
    const cells = useRowCells({ row: itemKey }) ?? [];
    const { length } = cells;
    const parts =
      lanes == null
        ? allOf(length)
        : partsOf(lanes, kept, isKept, isKept && showIndicator ? 1 : 0);
    // The radii read only numbers, so an equal look renders no corner again.
    const { topLeft, topRight, bottomLeft, bottomRight } = corners;
    const isLone = length === 1;
    const startRadius =
      top || last
        ? {
            topLeft: top ? topLeft : 0,
            topRight: top && isLone ? topRight : 0,
            bottomRight: last && isLone ? bottomRight : 0,
            bottomLeft: last ? bottomLeft : 0,
          }
        : undefined;
    const endRadius =
      top || last
        ? {
            topLeft: top && isLone ? topLeft : 0,
            topRight: top ? topRight : 0,
            bottomRight: last ? bottomRight : 0,
            bottomLeft: last && isLone ? bottomLeft : 0,
          }
        : undefined;
    const style = lanes == null ? undefined : { height: size };
    return (
      <tr
        className={CSS.BE("table", "row")}
        style={style}
        aria-rowindex={lanes == null ? undefined : index + (showIndicator ? 2 : 1)}
      >
        {showIndicator && !isKept && (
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
        {parts.map((part, at) => {
          if ("span" in part)
            return <Indicator.Gap key={`gap-${at}`} span={part.span} />;
          const { index: i } = part;
          if (i >= length) return null;
          const { key, config, fillColor, align } = cells[i];
          return (
            <VariantCell
              key={key}
              row={itemKey}
              column={columns[i].key}
              cellKey={key}
              config={config}
              fillColor={fillColor}
              align={align}
              width={columns[i].size}
              height={size}
              borderRadius={
                i === 0 ? startRadius : i === length - 1 ? endRadius : undefined
              }
              bottomInset={bottomInsets[i]}
              shiftX={colShifts?.[i] ?? 0}
              shiftY={shift}
              left={lefts?.[i]}
              top={stay}
              columnIndex={lanes == null ? undefined : i + (showIndicator ? 2 : 1)}
            />
          );
        })}
      </tr>
    );
  },
);
Row.displayName = "Row";

interface VariantCellProps extends Pick<table.Cell, "config" | "fillColor" | "align"> {
  row: string;
  column: string;
  cellKey: string;
  width: number;
  height: number;
  borderRadius?: border.CrudeRadius;
  bottomInset: number;
  shiftX: number;
  shiftY: number;
  /** The place of the cell for a screen reader, when not every cell is on the page. */
  columnIndex?: number;
  left?: number;
  top?: number;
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
    columnIndex,
    left,
    top,
  }: VariantCellProps): ReactElement => {
    const selected = Selection.useIsMember(cellKey);
    const dispatch = useSingleDispatch();
    const [fill] = Color.useValues([fillColor]);
    const { path } = Aether.useUnidirectional({
      aetherKey: cellKey,
      type: aetherTable.Cell.TYPE,
      schema: aetherTable.Cell.stateZ,
      state: { row, column },
    });
    const b = box.construct(xy.ZERO, { width, height });
    const shift = { x: shiftX, y: shiftY };
    const handleChange = (next: table.CellConfig) => {
      dispatch(table.setChanged({ row, key: cellKey, base: config, next }));
    };
    const Spec = Cell.resolveSpec(config.variant);
    return (
      <Cell.Cell
        cellKey={cellKey}
        box={b}
        borderRadius={borderRadius}
        fill={fill}
        shift={shift}
        left={left}
        top={top}
        selected={selected}
        columnIndex={columnIndex}
      >
        <Aether.Composite path={path}>
          <Spec.Content
            cellKey={cellKey}
            box={b}
            borderRadius={borderRadius}
            fill={fill}
            align={align}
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
