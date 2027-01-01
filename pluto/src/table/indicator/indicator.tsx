// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/Table.css";

import type { table } from "@synnaxlabs/client";
import { Cursor } from "@synnaxlabs/lyra/cursor";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { stopPropagation } from "@synnaxlabs/lyra/util";
import { box, direction, xy } from "@synnaxlabs/x";
import { type ReactElement, useRef } from "react";

import { CSS } from "@/css";
import type { Frozen } from "@/table/frozen";
import { transform } from "@/table/shift";
import type { Lane } from "@/table/window";

const ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZ";

/** Pixel size of an indicator strip, mirroring --pluto-table-indicator-size. */
export const SIZE = 4.5 * 6;

// getCellColumn maps a 0-based column index to a spreadsheet-style label ("A", "B",
// ... "Z", "AA", "AB", ...). Exported so consumers labeling cells outside the table
// (toolbar breadcrumbs, menu items) use the same convention the table renders.
export const getCellColumn = (index: number): string => {
  let label = "";
  for (let i = index; i >= 0; i = Math.floor(i / ALPHABET.length) - 1)
    label = ALPHABET[i % ALPHABET.length] + label;
  return label;
};

export interface ColumnsProps extends Pick<
  ItemProps,
  "onMovePress" | "onResizeStart" | "onFit"
> {
  columns: table.Column[];
  /** The indices of the columns that hold a selected cell. */
  selected: number[];
  /** True when every cell of the table is selected. */
  allSelected: boolean;
  editable: boolean;
  onSelect: (index: number, ev: React.MouseEvent) => void;
  onSelectAll: () => void;
  /** How far each column slides while a move previews where it lands. */
  shifts?: number[];
  /** The columns that are on the page. All of them when absent. */
  lanes?: Lane[];
  /** Where each column stays in view, if it does. */
  lefts?: Frozen.Places;
}

export const Columns = ({
  columns,
  selected,
  allSelected,
  editable,
  onSelect,
  onSelectAll,
  onResizeStart,
  onFit,
  onMovePress,
  shifts,
  lanes,
  lefts,
}: ColumnsProps): ReactElement => {
  const renderItem = (i: number): ReactElement => {
    const col = columns[i];
    return (
      <Item
        key={col.key}
        direction="x"
        index={i}
        itemKey={col.key}
        value={col.size}
        selected={selected.includes(i)}
        editable={editable}
        onResizeStart={onResizeStart}
        onFit={onFit}
        onSelect={onSelect}
        onMovePress={onMovePress}
        shift={shifts?.[i]}
        stay={lefts?.[i]}
      />
    );
  };
  return (
    <tr className={CSS.cls(CSS.BE("table", "row"), CSS.BE("table", "col-resizer"))}>
      <td
        className={CSS.cls(CSS.BE("table", "select-all"), CSS.selected(allSelected))}
        onClick={onSelectAll}
        onContextMenu={onSelectAll}
      />
      {lanes == null
        ? columns.map((_, i) => renderItem(i))
        : lanes.map(({ kind, index }, at) =>
            kind === "shown" ? renderItem(index) : <Gap key={`gap-${at}`} />,
          )}
    </tr>
  );
};
Columns.displayName = "Indicator.Columns";

/** Fills the place of rows or columns that are not on the page. */
export const Gap = ({ span }: { span?: number }): ReactElement => (
  <td className={CSS.BE("table", "gap")} colSpan={span} aria-hidden />
);

/** A drag of the edge of a row or column. */
export interface Resize {
  /** Shows the sizes after a drag of this distance, in px. */
  show: (by: number) => void;
  /** Stores the last sizes shown. */
  commit: () => void;
  /** Goes back to the sizes from before the drag. */
  cancel: () => void;
}

/** @returns the DOM id of the letter of a column or the number of a row. */
export const idOf = (dir: direction.Direction, key: string): string =>
  `resizer-${dir}-${key}`;

export interface ItemProps {
  direction: direction.Direction;
  index: number;
  /** Key of the row or column. */
  itemKey: string;
  value: number;
  editable: boolean;
  selected?: boolean;
  /** Starts a drag of the edge of the row or column with the given key. */
  onResizeStart: (key: string) => Resize;
  /** Handles a double click on the edge, which fits the size to the content. */
  onFit?: (key: string) => void;
  onSelect: (index: number, ev: React.MouseEvent) => void;
  /**
   * Handles a press on the label, which moves the row or column once the pointer
   * travels. The label does not move anything when absent.
   */
  onMovePress?: (key: string, ev: React.PointerEvent) => void;
  /** How far the row or column slides while a move previews where it lands. */
  shift?: number;
  /** Where the row or column stays in view, in px from the edge of the view. */
  stay?: number;
}

export const Item = ({
  direction: dir,
  index,
  itemKey,
  value,
  editable,
  selected = false,
  onResizeStart,
  onFit,
  onSelect,
  onMovePress,
  shift = 0,
  stay,
}: ItemProps): ReactElement => {
  const resizeRef = useRef<Resize | null>(null);
  const onDragStart = Cursor.useDrag({
    onStart: () => {
      resizeRef.current = onResizeStart(itemKey);
    },
    onMove: (b: box.Box) => resizeRef.current?.show(box.dim(b, dir, true)),
    onEnd: () => resizeRef.current?.commit(),
    onCancel: () => resizeRef.current?.cancel(),
  });
  const dim = direction.dimension(dir);
  const edge = direction.location(dir);
  const style = {
    [dim]: value,
    transform: transform(xy.construct(dir, shift)),
    [edge]: stay,
  };
  const label = dir === "x" ? getCellColumn(index) : index + 1;
  return (
    <td
      id={idOf(dir, itemKey)}
      className={CSS.cls(
        CSS.BE("table", "resizer"),
        CSS.dir(dir),
        stay != null && CSS.BEM("table", "resizer", "frozen"),
        CSS.selected(selected),
        Menu.CONTEXT_TARGET,
        selected && Menu.CONTEXT_SELECTED,
      )}
      style={style}
      onClick={(e) => onSelect(index, e)}
      onContextMenu={(e) => onSelect(index, e)}
    >
      <Text.Text
        className={CSS.cls(
          CSS.BE("table", "label"),
          onMovePress != null && Cursor.DRAG_CLASS,
        )}
        justify="center"
        align="center"
        square={false}
        onPointerDown={onMovePress == null ? undefined : (e) => onMovePress(itemKey, e)}
      >
        {label}
      </Text.Text>
      {editable && (
        <button
          aria-label={`Resize ${dir === "x" ? "column" : "row"} ${label}`}
          tabIndex={-1}
          className={Cursor.DRAG_CLASS}
          onClick={stopPropagation}
          onPointerDown={onDragStart}
          onDoubleClick={() => onFit?.(itemKey)}
        />
      )}
    </td>
  );
};
