// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { clipboard } from "@synnaxlabs/lyra/clipboard";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { isInputOrContentEditable } from "@synnaxlabs/lyra/util";
import { strings, type xy } from "@synnaxlabs/x";
import type { ClipboardEvent, ClipboardEventHandler, RefObject } from "react";

import { Borders } from "@/table/borders";
import { Cell } from "@/table/cells";
import { setCellFillColor } from "@/table/format";
import { growTo } from "@/table/insert";
import { blockOf, findCellPosition, layoutOf } from "@/table/layout";
import { useDispatch, useGetCurrent } from "@/table/queries";
import { type Need, widen } from "@/table/sizing";

// The "web " prefix is required: Chrome silently drops custom MIME types from
// the clipboard without it.
const MIME = "web application/synnax-table+json";
const VERSION = 2;

interface CellPayload extends Pick<table.Cell, "config" | "fillColor" | "borders"> {
  row: number;
  col: number;
}

interface Payload {
  version: number;
  cells: CellPayload[];
}

const describe = (p: Payload): string => strings.count(p.cells.length, "cell");

export interface UseClipboardParams {
  key: table.Key;
  selected?: string[];
  /**
   * Receives every cell that a paste wrote. A paste starts at the top left of a
   * selected block, and fills it when it holds a whole number of copies. Any other
   * selection pastes one copy at the cell selected last.
   */
  onPaste?: (overwrittenKeys: string[]) => void;
  /** Receives the cells that a cut copied, to erase them. Without it, a cut copies. */
  onCut?: (cells: string[]) => void;
  /** The element whose clipboard events do the work. */
  container?: RefObject<HTMLElement | null>;
}

export interface UseClipboardReturn {
  onCopy: ClipboardEventHandler;
  onCut: ClipboardEventHandler;
  onPaste: ClipboardEventHandler;
  copy: () => void;
  cut: () => void;
  paste: () => void;
}

// outerLinesOf returns the lines of a cell that are at the edge of the table.
const outerLinesOf = (
  { rows, columns }: table.Table,
  { x, y }: xy.XY,
): table.Borders => {
  const { top, bottom, left, right } = rows[y].cells[x].borders;
  return {
    ...(y === 0 && top != null && { top }),
    ...(y === rows.length - 1 && bottom != null && { bottom }),
    ...(x === 0 && left != null && { left }),
    ...(x === columns.length - 1 && right != null && { right }),
  };
};

// tile repeats the cells of a payload to fill a block that holds a whole number of
// copies.
const tile = (cells: CellPayload[], rows: number, cols: number): CellPayload[] => {
  const height = Math.max(...cells.map(({ row }) => row)) + 1;
  const width = Math.max(...cells.map(({ col }) => col)) + 1;
  if (rows % height !== 0 || cols % width !== 0) return cells;
  const across = cols / width;
  return Array.from({ length: (rows / height) * across }, (_, i) =>
    cells.map((c) => ({
      ...c,
      row: c.row + Math.floor(i / across) * height,
      col: c.col + (i % across) * width,
    })),
  ).flat();
};

export const useClipboard = ({
  key,
  selected,
  onPaste,
  onCut,
  container,
}: UseClipboardParams): UseClipboardReturn => {
  const { dispatch } = useDispatch();
  const selectedRef = useSyncedRef(selected ?? []);
  const getTable = useGetCurrent({ key });
  const { copy, cut, paste, remember, isCutting } = clipboard.useTriggers({
    mime: MIME,
    container,
  });

  // Writes the selected cells to the clipboard of the event. Returns their keys, which
  // are none when it wrote nothing.
  const write = (e: ClipboardEvent): string[] => {
    // The field of a control cell copies its own text.
    if (e.target instanceof HTMLInputElement) return [];
    // Defer to the browser if the user has a real text selection.
    const text = window.getSelection()?.toString();
    if (text != null && text.length > 0) return [];
    const t = getTable();
    if (t == null) return [];
    const rows = layoutOf(t.rows);
    const shown = Borders.shown(t.rows);
    const keys: string[] = [];
    const copied: CellPayload[] = [];
    for (const cellKey of selectedRef.current) {
      const p = findCellPosition(rows, cellKey);
      if (p == null) continue;
      const { config, fillColor } = t.rows[p.y].cells[p.x];
      const borders = shown.get(cellKey) ?? {};
      keys.push(cellKey);
      copied.push({ row: p.y, col: p.x, config, fillColor, borders });
    }
    if (copied.length === 0) return [];
    const minRow = Math.min(...copied.map(({ row }) => row));
    const minCol = Math.min(...copied.map(({ col }) => col));
    const cells = copied.map((c) => ({
      ...c,
      row: c.row - minRow,
      col: c.col - minCol,
    }));
    const payload: Payload = { version: VERSION, cells };
    const json = JSON.stringify(payload);
    e.preventDefault();
    e.clipboardData.setData(MIME, json);
    e.clipboardData.setData("text/plain", describe(payload));
    remember(json);
    return keys;
  };

  const handleCopy: ClipboardEventHandler = (e) => {
    const written = write(e);
    if (isCutting() && written.length > 0) onCut?.(written);
  };

  const handleCut: ClipboardEventHandler = (e) => {
    // A caret in the text of a cell cuts text, never the cell.
    if (isInputOrContentEditable(e)) return;
    const written = write(e);
    if (written.length > 0) onCut?.(written);
  };

  const handlePaste: ClipboardEventHandler = (e) => {
    if (isInputOrContentEditable(e)) return;
    const raw = e.clipboardData.getData(MIME);
    if (raw === "") return;
    let payload: Payload;
    try {
      payload = JSON.parse(raw) as Payload;
    } catch {
      return;
    }
    if (payload.version !== VERSION || payload.cells.length === 0) return;
    const sel = selectedRef.current;
    const t = getTable();
    if (t == null) return;
    const layout = layoutOf(t.rows);
    const block = blockOf(layout, sel);
    const start = block?.start ?? findCellPosition(layout, sel.at(-1) ?? "");
    if (start == null) return;
    const pasted =
      block == null
        ? payload.cells
        : tile(
            payload.cells,
            block.end.y - block.start.y + 1,
            block.end.x - block.start.x + 1,
          );
    e.preventDefault();

    const at = pasted.map(({ row, col }) => ({ x: start.x + col, y: start.y + row }));
    const { actions: added, grown } = growTo(
      t,
      Math.max(...at.map(({ y }) => y)) + 1,
      Math.max(...at.map(({ x }) => x)) + 1,
    );
    const { rows, columns } = grown;
    const changes: table.Action[] = [];
    const borders = new Map<string, table.Borders>();
    const needs: Need[] = [];
    pasted.forEach(({ config, fillColor, borders: lines }, i) => {
      const { x, y } = at[i];
      const target = rows[y].cells[x];
      // A row can be short of cells.
      if (target == null) return;
      const { key } = target;
      changes.push(
        table.setCell({ cell: { key, config } }),
        ...setCellFillColor(rows[y].key, target, fillColor),
      );
      const isNew = y >= t.rows.length || x >= t.columns.length;
      borders.set(key, { ...(isNew ? outerLinesOf(grown, at[i]) : {}), ...lines });
      const { minWidth = 0 } = Cell.REGISTRY[config.variant];
      if (config.variant !== target.config.variant) needs.push({ x, width: minWidth });
    });
    dispatch({
      key,
      actions: [
        ...added,
        ...changes,
        ...widen(columns, needs),
        ...Borders.replace(rows, borders),
      ],
    });
    onPaste?.([...borders.keys()]);
  };

  return {
    onCopy: handleCopy,
    onCut: handleCut,
    onPaste: handlePaste,
    copy,
    cut,
    paste,
  };
};
