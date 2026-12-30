// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { isComposing, isInputOrContentEditable } from "@synnaxlabs/lyra/util";
import { type box, xy } from "@synnaxlabs/x";
import { type RefObject, useLayoutEffect, useRef } from "react";

import { SCROLL_CLASS, useDrag } from "@/table/drag";
import { Indicator } from "@/table/indicator";
import {
  cellsInRegion,
  findCellPosition,
  nextCellPosition,
  type RowLayout,
} from "@/table/layout";
import { pointIn, rectOf, sizesOf } from "@/table/sizing";

const ARROWS: Record<string, xy.XY> = {
  ArrowUp: { x: 0, y: -1 },
  ArrowDown: { x: 0, y: 1 },
  ArrowLeft: { x: -1, y: 0 },
  ArrowRight: { x: 1, y: 0 },
};

// The two corners of a selected block. Shift moves the head and keeps the anchor.
interface Ends {
  anchor: string;
  head: string;
}

// The cell that the keys go on from once the selected cells are gone.
interface Place {
  // The top left cell of the selection, or the one that took its place.
  cell: string;
  rows: RowLayout[];
  isTaken: boolean;
}

// placeOf returns the top left cell of a block that is in the rows.
const placeOf = (rows: RowLayout[], { anchor, head }: Ends): Place | null => {
  const a = findCellPosition(rows, anchor);
  const b = findCellPosition(rows, head);
  if (a == null || b == null) return null;
  const cell = rows[Math.min(a.y, b.y)].cells[Math.min(a.x, b.x)];
  return { cell, rows, isTaken: false };
};

// follow returns the place after a change to the rows. A cell that is gone gives way to
// the one now at its position, or to the nearest one at the end of the table. Returns
// null when the selection was cleared, not removed.
const follow = (place: Place, rows: RowLayout[]): Place | null => {
  if (findCellPosition(rows, place.cell) != null)
    return place.isTaken ? { ...place, rows } : null;
  const at = findCellPosition(place.rows, place.cell);
  if (at == null) return null;
  const row = rows.at(Math.min(at.y, rows.length - 1));
  const cell = row?.cells.at(Math.min(at.x, row.cells.length - 1));
  return cell == null ? null : { cell, rows, isTaken: true };
};

// indexAt returns which of the rows or columns holds pos. Past an end, it is the last
// one at that end.
const indexAt = (items: { size: number }[], pos: number): number => {
  let edge = 0;
  const index = items.findIndex(({ size }) => pos < (edge += size));
  return index === -1 ? items.length - 1 : index;
};

// The room that a cell gets beside it when a key scrolls to it. The letters and the
// numbers fit in it, as in the scroll margin of a cell.
const ROOM = Indicator.SIZE;

// How far to scroll one axis to show a cell that is out of view, by the shortest way.
const nearest = (start: number, size: number, view: number): number => {
  const before = start - ROOM;
  const after = start + size + ROOM - view;
  if (before < 0 === after > 0) return 0;
  return Math.abs(before) < Math.abs(after) ? before : after;
};

// The position one step from another, or the last one that way.
const stepFrom = (
  rows: RowLayout[],
  at: xy.XY,
  step: xy.XY,
  toEdge: boolean,
): xy.XY => {
  if (!toEdge) return xy.translate(at, step);
  const last = { x: rows[at.y].cells.length - 1, y: rows.length - 1 };
  const end = (dir: "x" | "y"): number =>
    step[dir] === 0 ? at[dir] : step[dir] > 0 ? last[dir] : 0;
  return { x: end("x"), y: end("y") };
};

/**
 * @returns the key of the cell that holds the target of an event, or null when no cell
 * does. The target can be on the letter of a column, or in a dialog that a cell opened.
 */
export const cellAt = (
  rows: RowLayout[],
  target?: EventTarget | null,
): string | null => {
  const key = target instanceof Element ? target.closest("td")?.id : undefined;
  return key != null && findCellPosition(rows, key) != null ? key : null;
};

export interface UseSelectProps {
  rows: RowLayout[];
  columns: { size: number }[];
  /** The size of the strips with the letters and the numbers, in px. */
  inset: number;
  selected: string[];
  editable: boolean;
  /** The table element, which takes the focus with each new selection. */
  ref: RefObject<HTMLElement | null>;
  onChange?: (selected: string[]) => void;
}

export interface UseSelectReturn {
  /** Selects the cells. Shift then extends the block from the first to the last. */
  select: (cells: string[]) => void;
  /** Handles a click or a context menu on the number of a row. */
  selectRow: (index: number, e: React.MouseEvent) => void;
  /** Handles a click or a context menu on the letter of a column. */
  selectColumn: (index: number, e: React.MouseEvent) => void;
  selectAll: () => void;
  /** Handles a click or a context menu on the table, which selects the cell there. */
  onClick: (e: React.MouseEvent) => void;
  /** Handles a press on the table. A drag from cell to cell selects the block. */
  onPointerDown: (e: React.PointerEvent) => void;
  /**
   * Handles the arrow keys and Tab, and Enter in the text of a cell. It captures them,
   * because a text under edit keeps its keys to itself.
   */
  onKeyDownCapture: (e: React.KeyboardEvent) => void;
}

/** Drives which cells of a table are selected, from the pointer and the keyboard. */
export const useSelect = ({
  rows,
  columns,
  inset,
  selected,
  editable,
  ref,
  onChange,
}: UseSelectProps): UseSelectReturn => {
  const rowsRef = useSyncedRef(rows);
  const selectedRef = useSyncedRef(selected);
  const columnsRef = useSyncedRef(columns);
  const blockRef = useRef<Ends | null>(null);
  const placeRef = useRef<Place | null>(null);
  const pressedRef = useRef("");

  // The caller owns the selection and can change it, so a block with an end that is no
  // longer selected gives way to one from the first to the last selected cell.
  const currentBlock = (): Ends | null => {
    const keys = new Set(selectedRef.current);
    const cells = rowsRef.current.flatMap((r) => r.cells.filter((c) => keys.has(c)));
    const block = blockRef.current;
    if (block != null && cells.includes(block.anchor) && cells.includes(block.head))
      return block;
    const [anchor] = cells;
    const head = cells.at(-1);
    return anchor == null || head == null ? null : { anchor, head };
  };

  const commit = (cells: string[], block: Ends | null): void => {
    ref.current?.focus({ preventScroll: true });
    blockRef.current = block;
    if (block == null) placeRef.current = null;
    onChange?.(cells);
  };

  const select = (cells: string[]): void => {
    const [anchor] = cells;
    const head = cells.at(-1);
    commit(cells, anchor == null || head == null ? null : { anchor, head });
  };

  const selectBlock = (block: Ends): boolean => {
    const from = findCellPosition(rowsRef.current, block.anchor);
    const to = findCellPosition(rowsRef.current, block.head);
    if (from == null || to == null) return false;
    commit(cellsInRegion(rowsRef.current, from, to), block);
    return true;
  };

  const startDrag = useDrag({
    ref,
    onStart: () => {
      const cell = pressedRef.current;
      selectBlock({ anchor: cell, head: cell });
    },
    onMove: (_: box.Box, e: PointerEvent) => {
      const block = blockRef.current;
      if (ref.current == null || block == null) return;
      const rows = rowsRef.current;
      const { x, y } = pointIn(ref.current, inset, e);
      const head = rows.at(indexAt(rows, y))?.cells[indexAt(columnsRef.current, x)];
      if (head != null && head !== block.head)
        selectBlock({ anchor: block.anchor, head });
    },
  });

  // A touch drag scrolls the table, and a drag in text under edit selects the text.
  const handlePointerDown = (e: React.PointerEvent): void => {
    if (!editable || e.pointerType === "touch" || isInputOrContentEditable(e)) return;
    if (e.shiftKey || e.ctrlKey || e.metaKey) return;
    const cell = cellAt(rowsRef.current, e.target);
    if (cell == null) return;
    pressedRef.current = cell;
    startDrag(e);
  };

  // A press on a cell, a row, or a column acts on the cells it holds. With Shift, the
  // block starts at the cell that anchorOf takes from the position of the old anchor.
  const press = (
    cells: string[],
    e: React.MouseEvent,
    anchorOf: (at: xy.XY) => xy.XY,
  ): void => {
    if (!editable || cells.length === 0) return;
    const current = new Set(selectedRef.current);
    const allSelected = cells.every((k) => current.has(k));
    if (e.type === "contextmenu" && allSelected) {
      ref.current?.focus({ preventScroll: true });
      return;
    }
    const head = cells[cells.length - 1];
    const old = currentBlock();
    if (e.shiftKey && old != null) {
      const rows = rowsRef.current;
      const at = findCellPosition(rows, old.anchor);
      const from = at == null ? null : anchorOf(at);
      const anchor = from == null ? null : rows[from.y].cells[from.x];
      if (anchor != null && selectBlock({ anchor, head })) return;
    }
    const block = { anchor: cells[0], head };
    if (e.ctrlKey || e.metaKey) {
      if (cells.length === 1 && allSelected) current.delete(cells[0]);
      else cells.forEach((k) => current.add(k));
      commit([...current], block);
      return;
    }
    commit(cells, block);
  };

  const handleClick = (e: React.MouseEvent): void => {
    const cell = cellAt(rowsRef.current, e.target);
    if (cell != null) press([cell], e, (at) => at);
  };

  const selectAll = (): void => {
    if (editable) select(rowsRef.current.flatMap(({ cells }) => cells));
  };

  // Scrolls no further than it takes to show the cell.
  const reveal = (cell: string): void => {
    const el = ref.current;
    if (el == null) return;
    const td = el.querySelector(`td[id="${cell}"]`);
    if (td != null) return td.scrollIntoView({ block: "nearest", inline: "nearest" });
    const at = findCellPosition(rowsRef.current, cell);
    const view = el.closest(`.${SCROLL_CLASS}`);
    if (at == null || view == null) return;
    const sizes = sizesOf({ rows: rowsRef.current, columns: columnsRef.current });
    const { left, top, width, height } = rectOf(sizes, at);
    const table = el.getBoundingClientRect();
    const { left: viewLeft, top: viewTop } = view.getBoundingClientRect();
    view.scrollBy(
      nearest(table.left + inset + left - viewLeft, width, view.clientWidth),
      nearest(table.top + inset + top - viewTop, height, view.clientHeight),
    );
  };

  useLayoutEffect(() => {
    const block = currentBlock();
    if (block != null) placeRef.current = placeOf(rows, block);
    else if (placeRef.current != null)
      placeRef.current = follow(placeRef.current, rows);
  }, [rows, selected]);

  const handleKeyDown = (e: React.KeyboardEvent): void => {
    if (!editable || isComposing(e.nativeEvent)) return;
    const isTyping = isInputOrContentEditable(e);
    const isTab = e.key === "Tab";
    const isEnter = isTyping && e.key === "Enter";
    const arrow = isTyping ? undefined : ARROWS[e.key];
    if (arrow == null && !isTab && !isEnter) return;
    const rows = rowsRef.current;
    const { anchor, head } = currentBlock() ?? {};
    const extend = arrow != null && e.shiftKey;
    const from = isTyping ? cellAt(rows, e.target) : extend ? head : anchor;
    // Tab and Enter commit the text under edit, and move on from its cell.
    if (isTyping) {
      e.preventDefault();
      e.stopPropagation();
      ref.current?.focus({ preventScroll: true });
    }
    const at = from == null ? null : findCellPosition(rows, from);
    if (at == null) {
      const place = placeRef.current;
      if (place?.isTaken !== true) return;
      e.preventDefault();
      select([place.cell]);
      reveal(place.cell);
      return;
    }
    e.preventDefault();
    const back = e.shiftKey ? -1 : 1;
    let next: xy.XY | null;
    if (arrow != null) next = stepFrom(rows, at, arrow, e.metaKey || e.ctrlKey);
    else if (isEnter) next = xy.translate(at, { x: 0, y: back });
    else next = nextCellPosition(rows, at, back);
    const key = next == null ? undefined : rows[next.y]?.cells[next.x];
    if (key == null) return;
    if (extend && anchor != null) selectBlock({ anchor, head: key });
    else select([key]);
    reveal(key);
  };

  return {
    select,
    selectRow: (index, e) =>
      press(rowsRef.current[index]?.cells ?? [], e, ({ y }) => ({ x: 0, y })),
    selectColumn: (index, e) =>
      press(
        rowsRef.current.map(({ cells }) => cells[index]),
        e,
        ({ x }) => ({ x, y: 0 }),
      ),
    selectAll,
    onClick: handleClick,
    onPointerDown: handlePointerDown,
    onKeyDownCapture: handleKeyDown,
  };
};
