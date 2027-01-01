// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Channel, Synnax, Table } from "@synnaxlabs/pluto";

import { Category } from "@/feature/table/category";
import { Session } from "@/session";

type Block = Session.Table.CopiedCell[][];

const isAlignable = ({ variant }: Table.Cell.Config): boolean =>
  Table.Cell.REGISTRY[variant].alignable === true;

/**
 * @returns which copied cell each cell takes its properties from. The copied block
 * repeats from the top left of the selection to fill it. A selected block that is
 * smaller grows to hold the whole copy, up to the edge of the table.
 */
const assign = (
  copied: Block,
  rows: Table.RowLayout[],
  cellKeys: string[],
): Map<string, Session.Table.CopiedCell> => {
  const height = copied.length;
  const width = copied[0].length;
  const block = Table.blockOf(rows, cellKeys);
  const grows =
    block != null &&
    block.end.x - block.start.x < width &&
    block.end.y - block.start.y < height;
  const keys = new Set(
    grows
      ? Table.cellsInRegion(rows, block.start, {
          x: block.start.x + width - 1,
          y: block.start.y + height - 1,
        })
      : cellKeys,
  );
  const at = rows.flatMap(({ cells }, y) =>
    cells.flatMap((key, x) => (keys.has(key) ? [{ key, x, y }] : [])),
  );
  const left = Math.min(...at.map(({ x }) => x));
  const top = Math.min(...at.map(({ y }) => y));
  return new Map(
    at.map(({ key, x, y }) => [key, copied[(y - top) % height][(x - left) % width]]),
  );
};

// unitChannelOf returns the channel whose unit the redline or the step of a cell is in,
// or 0 for none.
const unitChannelOf = ({ config }: { config: Table.Cell.Config }): channel.Key => {
  if (config.variant === "readout") return config.channel;
  return config.variant === "setpoint" ? config.commandChannel : 0;
};

/** @returns the categories that a paste of the copied properties changes on cells. */
export const usePasteCategories = (cellKeys: string[]): Category.Key[] => {
  const copied = Session.Table.useSelectCopied();
  const rows = Table.useRows();
  const sources =
    copied == null || cellKeys.length === 0
      ? new Map<string, Session.Table.CopiedCell>()
      : assign(copied.cells, rows, cellKeys);
  const targets = Table.useCells({ cellKeys: [...sources.keys()] });
  return Category.KEYS.filter((c) =>
    [...sources].some(([key, { config }]) => {
      const target = targets.get(key);
      return target != null && Category.applies(config, target, c);
    }),
  );
};

/** Copies the properties of a block of cells and pastes them onto others. */
export interface Clipboard {
  /** Copies the properties of the cells, when they fill a block. */
  copy: (cellKeys: string[]) => void;
  /** Pastes the copied properties in the categories onto cells, as one edit. */
  paste: (cellKeys: string[], categories: Category.Key[]) => void;
}

/**
 * @returns the property clipboard of the table in scope. It reads the target cells at
 * paste time.
 */
export const useClipboard = (): Clipboard => {
  const client = Synnax.use();
  const getCurrent = Table.useRead();
  const dispatch = Table.useSingleDispatch();
  const setChanged = Table.useSetChanged();
  const sessionDispatch = Session.useDispatch();
  const getCopied = Session.Table.useGetCopied();
  const handleError = Status.useErrorHandler();
  const pasteBlock = (
    block: Block,
    cellKeys: string[],
    categories: Category.Key[],
  ): void => {
    const current = getCurrent();
    if (client == null || current == null) return;
    const { rows } = current;
    const sources = assign(block, Table.layoutOf(current), cellKeys);
    const shown = new Map(sources);
    const merges = Table.Merge.mergesOf(current);
    for (const key of sources.keys())
      if (Table.Merge.isCovered(merges, key)) shown.delete(key);
    const actions = setChanged(
      rows.flatMap(({ cells }) =>
        cells.flatMap(({ key, config: base }) => {
          const source = shown.get(key);
          if (source == null) return [];
          const next = Category.paste(source.config, base, categories, (key) =>
            Channel.cachedUnit(client, key),
          );
          return [{ key, base, next }];
        }),
      ),
    );
    if (categories.includes("style")) {
      for (const row of rows)
        for (const cell of row.cells) {
          const source = shown.get(cell.key);
          if (source == null) continue;
          const aligns = isAlignable(source.config) && isAlignable(cell.config);
          const look = aligns ? source : { ...source, align: cell.align };
          actions.push(...Table.setCellLook(row.key, cell, look));
        }
      const borders = new Map([...sources].map(([k, c]) => [k, c.borders]));
      actions.push(...Table.Borders.replace(rows, merges, borders));
    }
    if (actions.length > 0) dispatch(actions);
  };
  return {
    copy: (cellKeys) => {
      const current = getCurrent();
      if (client == null || current == null) return;
      const merges = Table.Merge.mergesOf(current);
      const shown = Table.Merge.shownOf(merges, cellKeys);
      // The properties of one merged cell are the ones of its first cell.
      const copied = shown.length === 1 ? shown : cellKeys;
      const block = Table.blockOf(Table.layoutOf(current), copied);
      if (block == null) return;
      const { start, end } = block;
      const borders = Table.Borders.shown(current.rows);
      if (shown.length === 1)
        borders.set(shown[0], Table.Borders.around(current.rows, merges, shown[0]));
      const cells = current.rows.slice(start.y, end.y + 1).map((row) =>
        row.cells.slice(start.x, end.x + 1).map((cell) => ({
          config: cell.config,
          ...Table.lookOf(cell),
          borders: borders.get(cell.key) ?? {},
        })),
      );
      const inlines = client.references.inlinesIn(cells);
      sessionDispatch(Session.Table.copyProperties({ cells, inlines }));
    },
    paste: (cellKeys, categories) => {
      const copied = getCopied();
      const current = getCurrent();
      if (client == null || copied == null || current == null) return;
      const { cells, inlines } = copied;
      const channels = [...cells.flat(), ...current.rows.flatMap((row) => row.cells)]
        .map(unitChannelOf)
        .filter((key) => key !== 0);
      handleError(async () => {
        const block = await client.references.fit(cells, current.project, inlines);
        // The units come from the cache, which can miss a channel of another window.
        await client.channels.retrieve({ where: { key: { in: channels } } });
        pasteBlock(block, cellKeys, categories);
      }, "Failed to paste properties");
    },
  };
};
