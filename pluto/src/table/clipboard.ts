// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type project,
  query,
  type Synnax as Client,
  type table,
} from "@synnaxlabs/client";
import { clipboard } from "@synnaxlabs/lyra/clipboard";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import { isInputOrContentEditable } from "@synnaxlabs/lyra/util";
import { csv, runtime, type xy } from "@synnaxlabs/x";
import type { ClipboardEvent, ClipboardEventHandler, RefObject } from "react";

import { Synnax } from "@/synnax";
import { Borders } from "@/table/borders";
import { Cell } from "@/table/cells";
import { growTo } from "@/table/insert";
import { findCellPosition, layoutOf } from "@/table/layout";
import { Merge } from "@/table/merge";
import { Paste } from "@/table/paste";
import { type Copy, place } from "@/table/place";
import { useRead } from "@/table/queries";
import { Scope } from "@/table/scope";
import { Text } from "@/text";

// The "web " prefix is required: Chrome silently drops custom MIME types from
// the clipboard without it.
const MIME_PREFIX = "web application/synnax-";
const MIME = `${MIME_PREFIX}table+json`;
const VERSION = 3;
const TEXT = "text/plain";

interface CellPayload extends Omit<table.Cell, "key">, Paste.BlockCell {}

interface Payload {
  version: number;
  cells: CellPayload[];
  /** What a paste draws for a text style that it cannot use. */
  looks: Text.Looks;
}

// fit returns the cells as a table of the project can hold them: a text style that it
// cannot use becomes its size and weight.
const fit = async (
  client: Client,
  { cells, looks }: Payload,
  project?: project.Key,
): Promise<CellPayload[]> => {
  const pasteRef = await Text.createPasteRef(client, cells, project, looks);
  return query.mapNamed(cells, (ref) => pasteRef(ref) ?? ref);
};

export interface UseClipboardParams extends Paste.UseTextParams {
  selected: string[];
  /**
   * @returns the value that a cell shows, for a cell whose config holds none, or null
   * until the table has read it. A copy gives it to other programs. Without it, these
   * cells are empty there.
   */
  textOf?: (cellKey: string) => string | null;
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

// blockTextOf returns the block that a spreadsheet reads for the cells. A cell between
// them that was not copied is empty.
const blockTextOf = (cells: CellPayload[], textAt: (i: number) => string): string => {
  const width = Math.max(...cells.map(({ col }) => col)) + 1;
  const height = Math.max(...cells.map(({ row }) => row)) + 1;
  const rows = Array.from({ length: height }, () => new Array<string>(width).fill(""));
  cells.forEach(({ row, col }, i) => {
    rows[row][col] = textAt(i);
  });
  return csv.formatBlock(rows);
};

// The keys that paste, as the person's keyboard shows them.
const pasteKeys = (): string => (runtime.getOS() === "macOS" ? "⌘V" : "Ctrl+V");

const useClipboardBase = ({
  key,
  selected,
  textOf,
  confirmLosses,
  chooseList,
  onPaste,
  onCut,
  container,
}: UseClipboardParams): UseClipboardReturn => {
  const client = Synnax.use();
  const dispatch = Merge.useDispatch({ key });
  const selectedRef = useSyncedRef(selected);
  const getTable = useRead({ key });
  const pasteText = Paste.useText({ key, confirmLosses, chooseList, onPaste });
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  const { copy, cut, paste, remember, isCutting } = clipboard.useTriggers({
    mime: MIME,
    container,
    takesText: true,
    onBlocked: () =>
      addStatus({
        variant: "warning",
        message: "Cannot read the clipboard",
        description: `Press \`${pasteKeys()}\` to paste.`,
      }),
  });

  // Writes the selected cells to the clipboard of the event. Returns their keys, which
  // are none when it wrote nothing.
  const write = (e: ClipboardEvent): string[] => {
    // The field of a control cell copies its own text.
    if (e.target instanceof HTMLInputElement) return [];
    // Defer to the browser if the user has a real text selection.
    const marked = window.getSelection()?.toString();
    if (marked != null && marked.length > 0) return [];
    const t = getTable();
    if (client == null || t == null) return [];
    const rows = layoutOf(t);
    const shown = Borders.shown(t.rows);
    const held = Merge.heldIn(Merge.mergesOf(t), selectedRef.current);
    const keys: string[] = [];
    const copied: CellPayload[] = [];
    for (const cellKey of selectedRef.current) {
      const p = findCellPosition(rows, cellKey);
      if (p == null) continue;
      const { config, fillColor, align } = t.rows[p.y].cells[p.x];
      const borders = shown.get(cellKey) ?? {};
      const merge = held.get(cellKey)?.mark;
      keys.push(cellKey);
      copied.push({ row: p.y, col: p.x, config, fillColor, align, borders, merge });
    }
    if (copied.length === 0) return [];
    const minRow = Math.min(...copied.map(({ row }) => row));
    const minCol = Math.min(...copied.map(({ col }) => col));
    const cells = copied.map((c) => ({
      ...c,
      row: c.row - minRow,
      col: c.col - minCol,
    }));
    const looks = Text.looksIn(client, cells);
    const payload: Payload = { version: VERSION, cells, looks };
    const json = JSON.stringify(payload);
    const texts = cells.map(
      ({ config }, i) => Cell.textOf(config) ?? (textOf == null ? "" : textOf(keys[i])),
    );
    const text = blockTextOf(cells, (i) => texts[i] ?? "");
    e.preventDefault();
    e.clipboardData.setData(MIME, json);
    e.clipboardData.setData(TEXT, text);
    remember(json, text);
    if (texts.includes(null))
      addStatus({
        variant: "warning",
        message: "Some values were not copied",
        description: "The table had not read them yet. Copy the cells again.",
      });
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

  const pasteCells = async (
    client: Client,
    payload: Payload,
    selected: string[],
  ): Promise<void> => {
    const cells = await fit(client, payload, getTable()?.project);
    // Read after the wait, so the paste goes into the table as it is now.
    const t = getTable();
    if (t == null) return;
    const at = Paste.targetsOf(t, cells, selected);
    if (at.length === 0) return;
    const { actions: added, grown } = growTo(
      t,
      Math.max(...at.map(({ y }) => y)) + 1,
      Math.max(...at.map(({ x }) => x)) + 1,
    );
    const targets = at.map(({ x, y }) => grown.rows[y].cells[x]);
    const marks = Merge.remark(
      at.map(({ cell: { merge: mark }, copy }) => ({ mark, copy })),
      (mark) => cells.filter(({ merge }) => merge === mark).length,
    );
    const merges = Merge.mergesOf(grown);
    const copies = at.flatMap(({ x, y, cell }, i): Copy[] => {
      const { config, fillColor, align, borders } = cell;
      const { minWidth = 0 } = Cell.REGISTRY[config.variant];
      const linesAt = (place: xy.XY): table.Borders => ({
        ...outerLinesOf(grown, place),
        ...borders,
      });
      const copy: Copy = {
        x,
        y,
        config,
        fillColor,
        align,
        borders: linesAt({ x, y }),
        merge: marks[i],
        width: config.variant === targets[i].config.variant ? 0 : minWidth,
      };
      const merged = merges.get(targets[i].key);
      if (cells.length > 1 || merged == null) return [copy];
      // One cell fills a merged cell, and its lines go round all of it.
      const [, ...covered] = Merge.placesIn(grown, merged);
      return [
        { ...copy, merge: merged.mark },
        ...covered.map(({ cell, ...place }) => ({
          ...cell,
          ...place,
          borders: linesAt(place),
          width: 0,
        })),
      ];
    });
    dispatch([...added, ...place(grown, copies)]);
    onPaste?.(targets.map(({ key }) => key));
  };

  const handlePaste: ClipboardEventHandler = (e) => {
    if (isInputOrContentEditable(e)) return;
    const raw = e.clipboardData.getData(MIME);
    if (raw === "") {
      // The text of a copied schematic only describes it.
      if (e.clipboardData.types.some((type) => type.startsWith(MIME_PREFIX))) return;
      const text = e.clipboardData.getData(TEXT);
      if (text === "") return;
      e.preventDefault();
      pasteText(text, selectedRef.current);
      return;
    }
    let payload: Payload;
    try {
      payload = JSON.parse(raw) as Payload;
    } catch {
      return;
    }
    if (payload.version !== VERSION || payload.cells.length === 0) return;
    const t = getTable();
    if (client == null || t == null) return;
    const selected = selectedRef.current;
    if (Paste.targetsOf(t, payload.cells, selected).length === 0) return;
    e.preventDefault();
    handleError(
      async () => await pasteCells(client, payload, selected),
      "Failed to paste",
    );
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

/** Copies, cuts, and pastes cells of the table in scope. */
export const useClipboard = Scope.bindHook(useClipboardBase);
