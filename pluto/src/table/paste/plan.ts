// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { csv, type xy } from "@synnaxlabs/x";

import { Channel } from "@/channel";
import { Cell } from "@/table/cells";
import type { Loss } from "@/table/change";
import { Drop } from "@/table/drop";
import { growTo } from "@/table/insert";
import { Merge } from "@/table/merge";
import type { Named } from "@/table/names";
import { type BlockCell, targetsOf } from "@/table/paste/targets";
import { type Need, widen } from "@/table/sizing";

/** A cell of a block of text. */
export interface TextCell extends BlockCell {
  text: string;
}

/** @returns the cells of a block that a spreadsheet put on the clipboard as text. */
export const parse = (text: string): TextCell[] =>
  // With no tab, the parser would split a list of one column at its commas.
  csv
    .parseBlock(text, { delimiter: "\t", keepEmptyRows: true })
    .flatMap((fields, row) =>
      fields.map((field, col) => ({ row, col, text: csv.removeFormulaGuard(field) })),
    );

// Whether a text can name a channel. A number is what a copy of a readout wrote.
const canName = (text: string): boolean => text !== "" && Number.isNaN(Number(text));

/**
 * @returns the texts of a list of one column that can each name a channel, or none for
 * any other block.
 */
export const namesInList = (cells: TextCell[]): string[] => {
  const filled = cells.map(({ text }) => text).filter((text) => text !== "");
  const isList = filled.length > 1 && cells.every(({ col }) => col === 0);
  return isList && filled.every(canName) ? filled : [];
};

/** @returns what a cell does with a name, or null when no single channel has it. */
export const entryOf = (name: string, named: Named): Channel.DropEntry | null => {
  const found = named.get(name) ?? [];
  // A name goes to one cell, so a command and its state do not share one.
  return found.length === 1 ? (Channel.dropEntriesOf(found)[0] ?? null) : null;
};

export interface PlanOptions {
  selected: string[];
  /** The channels that the caller looked up. */
  named: Named;
}

/** What a paste of text does to a table. */
export interface Plan {
  actions: table.Action[];
  /** The keys of the cells that the paste covers. */
  cells: string[];
  /** The content that cells lose to a channel. */
  losses: Loss[];
  /** The texts that a readout or a control could not take as the name of a channel. */
  missing: string[];
}

/** What a paste of text does when each cell of the block goes to one cell. */
export interface CellsPlan extends Plan {
  /** The texts that can name a channel for a readout or a control. */
  names: string[];
  /** Whether a text cell takes one of the texts. */
  hasText: boolean;
}

const keysOf = ({ rows }: table.Table, at: xy.XY[]): string[] =>
  at.map(({ x, y }) => rows[y].cells[x].key);

/**
 * @returns what a paste of text does to a table, cell by cell. A text cell takes the
 * text. A readout or a control takes the channel that the text names, and keeps its
 * content when it names none. One with no content becomes a text cell instead. The
 * table gets the rows and columns that the block needs.
 */
export const planOf = (
  t: table.Table,
  block: TextCell[],
  { selected, named }: PlanOptions,
): CellsPlan => {
  const targets = targetsOf(t, block, selected);
  const { actions: added, grown } = growTo(
    t,
    Math.max(0, ...targets.map(({ y }) => y + 1)),
    Math.max(0, ...targets.map(({ x }) => x + 1)),
  );
  const merges = Merge.mergesOf(grown);
  const names = new Set<string>();
  const missing = new Set<string>();
  const losses: Loss[] = [];
  const needs: Need[] = [];
  const changes: table.Action[] = [];
  let hasText = false;
  for (const { x, y, cell } of targets) {
    const { text } = cell;
    const { key, config } = grown.rows[y].cells[x];
    const set = (next: Cell.Config, lost: string[] = []): void => {
      changes.push(table.setCell({ cell: { key, config: next } }));
      if (lost.length > 0) losses.push({ x, y, lost });
      if (next.variant === config.variant) return;
      const { minWidth: width = 0 } = Cell.REGISTRY[next.variant];
      needs.push(Merge.needOf(merges, grown.columns, key, { x, width }));
    };
    if (config.variant === "text") {
      hasText ||= text !== "";
      set(Cell.setText(config, text));
      continue;
    }
    if (text === "") continue;
    if (canName(text)) names.add(text);
    const entry = entryOf(text, named);
    if (entry != null) {
      const { config: next, lost } = Drop.bindEntry(config, entry);
      set(next, lost);
    } else if (Cell.isEmpty(config))
      set(Cell.setText(Cell.changeConfig(config, "text"), text));
    else missing.add(text);
  }
  return {
    actions: [...added, ...changes, ...widen(grown.columns, needs)],
    cells: keysOf(grown, targets),
    losses,
    missing: [...missing],
    names: [...names],
    hasText,
  };
};

export interface ListPlanOptions
  extends PlanOptions, Pick<Drop.PlanOptions, "widthOf"> {}

/**
 * @returns what a paste of a list of channel names does to a table when the names go in
 * as channels, or null when no selected cell is left. The channels go down from the
 * first cell as in a drop, one for each line, and an empty line leaves its row alone.
 */
export const planListOf = (
  t: table.Table,
  block: TextCell[],
  { selected, named, widthOf }: ListPlanOptions,
): Plan | null => {
  const [start] = targetsOf(t, block, selected);
  if (start == null) return null;
  const [target] = keysOf(t, [start]);
  const entries = block.map(({ text }) => entryOf(text, named));
  const { actions, cells } = Drop.planOf(t, entries, { target, selected: [], widthOf });
  return {
    actions,
    cells: cells.map(({ key }) => key),
    losses: cells.filter(({ lost }) => lost.length > 0),
    missing: [],
  };
};
