// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { type border, box, type color, xy } from "@synnaxlabs/x";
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
  bottomInsetOf: Borders.BottomInsetOf;
  showIndicator?: boolean;
  onSelect: (index: number, ev: React.MouseEvent) => void;
  /** How far the row slides while a move previews where it lands. */
  shift?: number;
  /** How far each column slides while a move previews where it lands. */
  colShifts?: number[];
  /** The columns that are on the page. All of them when absent. */
  lanes?: Lane[];
  /** The cells that wait for their content. */
  late?: ReadonlySet<string>;
  /** Whether only the kept cells of the row are on the page. */
  isKept?: boolean;
  /** The indices of the cells that are on the page wherever they are. */
  kept?: ReadonlySet<number>;
  /** Where the row stays in view, if it does. */
  top?: number;
  /** Where each column stays in view, if it does. */
  lefts?: Frozen.Places;
  /** The cells that are part of a merged cell, when the row has any. */
  merged?: Merge.DrawnCells;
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
    bottomInsetOf,
    showIndicator = true,
    onResizeStart,
    onSelect,
    onMovePress,
    shift = 0,
    colShifts,
    lanes,
    late,
    isKept = false,
    kept = NONE,
    top: stay,
    lefts,
    merged,
  }: RowProps): ReactElement => {
    // Only the row reads the table. If each cell looked for itself, every change would
    // scan the whole row once for each of its cells.
    const cells = useRowCells({ row: itemKey }) ?? [];
    const parts =
      lanes == null
        ? allOf(cells.length)
        : partsOf(lanes, kept, isKept, isKept && showIndicator ? 1 : 0);
    // The radii read only the length, so a changed cell does not render the corners.
    const borderRadii = useRadii(cells.length, index === 0, last, corners);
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
          if (i >= cells.length) return null;
          const { key, config, fillColor, align } = cells[i];
          const drawn = merged?.get(key);
          const isCovered = drawn != null && drawn.content == null;
          return (
            <RowCell
              key={key}
              cellKey={key}
              row={itemKey}
              column={columns[i].key}
              config={config}
              fillColor={isCovered ? drawn.fillColor : fillColor}
              align={align}
              width={columns[i].size}
              height={size}
              borderRadius={borderRadii[i]}
              bottomInset={bottomInsetOf(index, i)}
              shiftX={colShifts?.[i] ?? 0}
              shiftY={shift}
              left={lefts?.[i]}
              top={stay}
              columnIndex={lanes == null ? undefined : i + (showIndicator ? 2 : 1)}
              isEmpty={isCovered || late?.has(key) === true}
              merged={drawn?.content}
            />
          );
        })}
      </tr>
    );
  },
);
Row.displayName = "Row";

interface VariantContentProps extends Pick<table.Cell, "config" | "align"> {
  cellKey: string;
  row: string;
  column: string;
  width: number;
  height: number;
  borderRadius?: border.CrudeRadius;
  bottomInset: number;
  fill?: color.Color;
  /** The place of the content, when the cell is the first one of a merged cell. */
  merged?: Merge.Content;
}

// VariantContent renders what the variant of a cell shows. It takes no position, so a
// resize renders only the cells of its row or column: the table on the canvas places
// what they draw. It does not know if the cell is selected, so a selection renders only
// the <td> of the cells that it changes.
const VariantContent = memo(
  ({
    row,
    column,
    cellKey,
    config,
    align,
    width,
    height,
    borderRadius,
    bottomInset,
    fill,
    merged,
  }: VariantContentProps): ReactElement => {
    const dispatch = useSingleDispatch();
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
    const handleChange = (next: table.CellConfig) => {
      dispatch(table.setChanged({ row, key: cellKey, base: config, next }));
    };
    const Spec = Cell.resolveSpec(config.variant);
    return (
      <Aether.Composite path={path}>
        <Spec.Content
          cellKey={cellKey}
          box={box.construct(xy.ZERO, { width, height })}
          borderRadius={merged?.borderRadius ?? borderRadius}
          fill={fill}
          align={align}
          bottomInset={merged?.bottomInset ?? bottomInset}
          onChange={handleChange}
          {...config}
        />
      </Aether.Composite>
    );
  },
);
VariantContent.displayName = "VariantContent";

interface RowCellProps
  extends Omit<VariantContentProps, "fill">, Pick<table.Cell, "fillColor"> {
  shiftX: number;
  shiftY: number;
  /** The place of the cell for a screen reader, when not every cell is on the page. */
  columnIndex?: number;
  left?: number;
  top?: number;
  /**
   * Whether the cell shows only its fill and its part of the selection: a merged cell
   * covers it, or it waits for its content.
   */
  isEmpty: boolean;
}

// RowCell renders the <td> of a cell. The <td> stays the same element when its content
// comes, so a press on an empty cell keeps its target.
const RowCell = memo(
  ({
    fillColor,
    shiftX,
    shiftY,
    columnIndex,
    left,
    top,
    isEmpty,
    ...content
  }: RowCellProps): ReactElement => {
    const { cellKey, width, height, borderRadius, merged } = content;
    const selected = Selection.useIsMember(cellKey);
    const [fill] = Color.useValues([fillColor]);
    const area = Merge.useArea(merged);
    return (
      <Cell.Cell
        cellKey={cellKey}
        box={box.construct(xy.ZERO, { width, height })}
        borderRadius={borderRadius}
        fill={fill}
        shift={{ x: shiftX, y: shiftY }}
        left={left}
        top={top}
        merged={merged == null || area == null ? undefined : { ...merged, area }}
        selected={selected}
        columnIndex={columnIndex}
      >
        {!isEmpty && (
          <VariantContent
            {...content}
            fill={fill}
            width={area?.width ?? width}
            height={area?.height ?? height}
          />
        )}
      </Cell.Cell>
    );
  },
);
RowCell.displayName = "RowCell";
