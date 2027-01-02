// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { isComposing, isInputOrContentEditable } from "@synnaxlabs/lyra/util";
import { type direction, xy } from "@synnaxlabs/x";
import { type RefObject, useLayoutEffect, useRef } from "react";

import { SCROLL_CLASS, useDrag } from "@/table/drag";
import { Frozen } from "@/table/frozen";
import {
  type Block,
  boundsOf,
  cellsInRegion,
  findCellPosition,
  nextCellPosition,
  type RowLayout,
} from "@/table/layout";
import { Merge } from "@/table/merge";
import { rectOf, sizesOf } from "@/table/sizing";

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

const endsOf = (cells: string[]): Ends | null => {
  const [anchor] = cells;
  const head = cells.at(-1);
  return anchor == null || head == null ? null : { anchor, head };
};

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
  merges: Merge.Merges;
  columns: { size: number }[];
  /** The size of the strips with the letters and the numbers, in px. */
  inset: number;
  frozen: Frozen.Frozen;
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
  merges,
  columns,
  inset,
  frozen,
  selected,
  editable,
  ref,
  onChange,
}: UseSelectProps): UseSelectReturn => {
  const rowsRef = useSyncedRef(rows);
  const mergesRef = useSyncedRef(merges);
  const selectedRef = useSyncedRef(selected);
  const columnsRef = useSyncedRef(columns);
  const blockRef = useRef<Ends | null>(null);
  const placeRef = useRef<Place | null>(null);
  const pressedRef = useRef("");
  const { os } = Shortcut.useContext();

  // The caller owns the selection and can change it, so a block with an end that is no
  // longer selected gives way to one from the first to the last selected cell.
  const currentBlock = (): Ends | null => {
    if (selectedRef.current.length === 0) return null;
    const keys = new Set(selectedRef.current);
    const cells = rowsRef.current.flatMap((r) => r.cells.filter((c) => keys.has(c)));
    const block = blockRef.current;
    if (block != null && cells.includes(block.anchor) && cells.includes(block.head))
      return block;
    return endsOf(cells);
  };

  const commit = (cells: string[], block: Ends | null): void => {
    ref.current?.focus({ preventScroll: true });
    blockRef.current = block;
    if (block == null) placeRef.current = null;
    onChange?.(cells);
  };

  const select = (cells: string[]): void => commit(cells, endsOf(cells));

  // Selects the block between two cells, which holds all of each merged cell in it. The
  // letters and the numbers select only their own columns and rows.
  const selectBlock = (block: Ends, isWhole: boolean = true): boolean => {
    const from = findCellPosition(rowsRef.current, block.anchor);
    const to = findCellPosition(rowsRef.current, block.head);
    if (from == null || to == null) return false;
    const region = boundsOf([from, to]);
    const { start, end } = isWhole ? Merge.wholeOf(mergesRef.current, region) : region;
    commit(cellsInRegion(rowsRef.current, start, end), block);
    return true;
  };

  // The block of the merged cell that holds a cell, or of the cell alone.
  const extentOf = (cell: string, at: xy.XY): Block =>
    mergesRef.current.get(cell) ?? { start: at, end: at };

  const startDrag = useDrag({
    ref,
    inset,
    frozen: frozen.size,
    onStart: () => {
      const cell = pressedRef.current;
      selectBlock({ anchor: cell, head: cell });
    },
    onMove: ({ x, y }: xy.XY) => {
      const block = blockRef.current;
      if (block == null) return;
      const rows = rowsRef.current;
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
  // Without anchorOf, the cells are one cell for the person.
  const press = (
    cells: string[],
    e: React.MouseEvent,
    anchorOf?: (at: xy.XY) => xy.XY,
  ): void => {
    if (!editable || cells.length === 0) return;
    // On macOS, a ⌃ click also sends a contextmenu event, which selects as a right
    // click does.
    if (e.type !== "contextmenu" && Select.opensMenu(e, os)) return;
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
      const from = at == null ? null : (anchorOf?.(at) ?? at);
      const anchor = from == null ? null : rows[from.y].cells[from.x];
      if (anchor != null && selectBlock({ anchor, head }, anchorOf == null)) return;
    }
    const block = { anchor: cells[0], head };
    if (Select.togglesKey(e, os)) {
      if (anchorOf == null && allSelected) cells.forEach((k) => current.delete(k));
      else cells.forEach((k) => current.add(k));
      commit([...current], block);
      return;
    }
    commit(cells, block);
  };

  const handleClick = (e: React.MouseEvent): void => {
    const cell = cellAt(rowsRef.current, e.target);
    if (cell != null) press(Merge.allOf(mergesRef.current, [cell]), e);
  };

  const selectAll = (): void => {
    if (editable) select(rowsRef.current.flatMap(({ cells }) => cells));
  };

  // Scrolls no further than it takes to show the cell beside the frozen ones. The cell
  // may not be on the page, so its place comes from the sizes.
  const reveal = (cell: string): void => {
    const el = ref.current;
    const view = el?.closest(`.${SCROLL_CLASS}`);
    const own = findCellPosition(rowsRef.current, cell);
    if (el == null || view == null || own == null) return;
    const { start: at, end } = extentOf(cell, own);
    const sizes = sizesOf({ rows: rowsRef.current, columns: columnsRef.current });
    const rect = rectOf(sizes, at, end);
    const table = el.getBoundingClientRect();
    const shown = view.getBoundingClientRect();
    const stays = Frozen.staysOf(frozen, at);
    // The scrollbars cover what is past the client size.
    const by = (
      dir: direction.Direction,
      start: number,
      length: number,
      size: number,
    ) => {
      if (stays[dir]) return 0;
      const before = start - frozen.size[dir];
      if (before < 0) return before;
      return Math.min(before, Math.max(0, inset + start + length - size));
    };
    view.scrollBy(
      by("x", table.left - shown.left + rect.left, rect.width, view.clientWidth),
      by("y", table.top - shown.top + rect.top, rect.height, view.clientHeight),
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
      selectBlock({ anchor: place.cell, head: place.cell });
      reveal(place.cell);
      return;
    }
    e.preventDefault();
    const merges = mergesRef.current;
    const back = e.shiftKey ? -1 : 1;
    // A step leaves a merged cell from its far edge, in the row or column of the cell
    // that an earlier step came to.
    const { start, end } = extentOf(rows[at.y].cells[at.x], at);
    const leave = ({ x, y }: xy.XY): xy.XY => ({
      x: x === 0 ? at.x : x > 0 ? end.x : start.x,
      y: y === 0 ? at.y : y > 0 ? end.y : start.y,
    });
    let next: xy.XY | null;
    if (arrow != null)
      next = stepFrom(rows, leave(arrow), arrow, e.metaKey || e.ctrlKey);
    else if (isEnter) {
      const down = { x: 0, y: back };
      next = xy.translate(leave(down), down);
    } else {
      next = nextCellPosition(rows, at, back);
      while (next != null && Merge.isCovered(merges, rows[next.y].cells[next.x]))
        next = nextCellPosition(rows, next, back);
    }
    const key = next == null ? undefined : rows[next.y]?.cells[next.x];
    if (key == null) return;
    selectBlock({ anchor: extend && anchor != null ? anchor : key, head: key });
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
