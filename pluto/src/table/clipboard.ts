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
import { id, strings, uuid } from "@synnaxlabs/x";
import type { ClipboardEvent, ClipboardEventHandler, RefObject } from "react";

import { Borders } from "@/table/borders";
import { Cell } from "@/table/cells";
import { formatOf, type RowFormat, setCellFill } from "@/table/format";
import {
  blockOf,
  findCellPosition,
  layoutOf,
  useDispatch,
  useGetCurrent,
} from "@/table/queries";

// The "web " prefix is required: Chrome silently drops custom MIME types from
// the clipboard without it.
const MIME = "web application/synnax-table+json";
const VERSION = 2;
const BASE_ROW_SIZE = table.rowZ.parse({}).size;
const BASE_COL_SIZE = table.columnZ.parse({}).size;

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
    const sel = selectedRef.current;
    const rows = layoutOf(t.rows);
    const shown = Borders.shown(formatOf(t.rows));
    const keys: string[] = [];
    const copied: CellPayload[] = [];
    let minRow = Number.POSITIVE_INFINITY;
    let minCol = Number.POSITIVE_INFINITY;
    for (const cellKey of sel) {
      const p = findCellPosition(rows, cellKey);
      if (p == null) continue;
      const { config, fillColor } = t.rows[p.y].cells[p.x];
      const borders = shown.get(cellKey) ?? {};
      if (p.y < minRow) minRow = p.y;
      if (p.x < minCol) minCol = p.x;
      keys.push(cellKey);
      copied.push({ row: p.y, col: p.x, config, fillColor, borders });
    }
    if (copied.length === 0) return [];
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
    const anchorPos = block?.start ?? findCellPosition(layout, sel.at(-1) ?? "");
    if (anchorPos == null) return;
    const pasted =
      block == null
        ? payload.cells
        : tile(
            payload.cells,
            block.end.y - block.start.y + 1,
            block.end.x - block.start.x + 1,
          );
    e.preventDefault();

    const existingRows = t.rows.length;
    const existingCols = t.columns.length;
    let maxRow = existingRows - 1;
    let maxCol = existingCols - 1;
    for (const c of pasted) {
      const r = anchorPos.y + c.row;
      const col = anchorPos.x + c.col;
      if (r > maxRow) maxRow = r;
      if (col > maxCol) maxCol = col;
    }
    const targetRows = maxRow + 1;
    const targetCols = maxCol + 1;

    const actions: table.Action[] = [];
    const defaultConfig = Cell.defaultConfig("text");
    // The format of each cell after the new rows and columns land.
    const formats: RowFormat[] = formatOf(t.rows);
    // keyAt maps a final-state grid position to the cell key at that position. Existing
    // positions use the current document keys; newly-added positions get fresh UUIDs
    // that are baked into the addCol/addRow actions below so the post-batch state is
    // fully resolved.
    const keyAt: Record<string, string> = {};
    const posKey = (r: number, c: number): string => `${r},${c}`;
    for (let r = 0; r < existingRows; r++)
      for (let c = 0; c < existingCols; c++) {
        const k = t.rows[r]?.cells[c]?.key;
        if (k != null) keyAt[posKey(r, c)] = k;
      }

    const newColCount = Math.max(0, targetCols - existingCols);
    for (let i = 0; i < newColCount; i++) {
      const colIdx = existingCols + i;
      const cellsForExistingRows: table.Cell[] = [];
      for (let r = 0; r < existingRows; r++) {
        const newKey = uuid.create();
        keyAt[posKey(r, colIdx)] = newKey;
        cellsForExistingRows.push({ key: newKey, config: defaultConfig, borders: {} });
        formats[r].cells.push({ key: newKey, borders: {} });
      }
      actions.push(
        table.addCol({
          index: colIdx,
          size: BASE_COL_SIZE,
          cells: cellsForExistingRows,
        }),
      );
    }

    const newRowCount = Math.max(0, targetRows - existingRows);
    for (let i = 0; i < newRowCount; i++) {
      const rowIdx = existingRows + i;
      const cellsForAllCols: table.Cell[] = [];
      for (let c = 0; c < targetCols; c++) {
        const newKey = uuid.create();
        keyAt[posKey(rowIdx, c)] = newKey;
        cellsForAllCols.push({ key: newKey, config: defaultConfig, borders: {} });
      }
      const rowKey = id.create();
      formats.push({
        key: rowKey,
        cells: cellsForAllCols.map(({ key }) => ({ key, borders: {} })),
      });
      actions.push(
        table.addRow({
          key: rowKey,
          index: rowIdx,
          size: BASE_ROW_SIZE,
          cells: cellsForAllCols,
        }),
      );
    }

    const overwritten: string[] = [];
    const borders = new Map<string, table.Borders>();
    for (const c of pasted) {
      const r = anchorPos.y + c.row;
      const col = anchorPos.x + c.col;
      const k = keyAt[posKey(r, col)];
      if (k == null) continue;
      const { key: rowKey, cells } = formats[r];
      actions.push(
        table.setCell({ cell: { key: k, config: c.config } }),
        ...setCellFill(rowKey, cells[col], c.fillColor),
      );
      borders.set(k, c.borders);
      overwritten.push(k);
    }
    actions.push(...Borders.replace(formats, borders));
    dispatch({ key, actions });
    if (actions.length > 0) onPaste?.(overwritten);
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
