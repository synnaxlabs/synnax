// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, table } from "@synnaxlabs/client";
import { type direction, unique, type xy } from "@synnaxlabs/x";

import { Channel } from "@/channel";
import { after } from "@/table/after";
import { Cell } from "@/table/cells";
import { namesAfter, textAfter } from "@/table/fill/series";
import { clearCopy, ENDS, type Growth, insert } from "@/table/insert";
import { blockOf, layoutOf } from "@/table/layout";
import { Merge } from "@/table/merge";
import { type Copy, place } from "@/table/place";
import type { Preview } from "@/table/preview";

/** How far a fill goes past the selected block. */
export interface Extent {
  direction: direction.Direction;
  /** The number of rows or columns. A negative number goes up or to the left. */
  count: number;
}

/** A cell that a fill changes. */
export interface PlannedCell extends xy.XY {
  key: string;
  /** The names and texts that the cell gets. */
  labels: Preview.Label[];
}

/** What a fill does to a table. */
export interface Plan {
  actions: table.Action[];
  /** The table with the rows and columns that the fill adds. */
  grown: table.Table;
  /** The merged cells after the fill. */
  merges: Merge.Merges;
  cells: PlannedCell[];
  /** The names of the channels that could fit, for the caller to look up. */
  names: string[];
  /** The names that could fit, for each channel that the fill leaves out. */
  missing: string[][];
}

export interface PlanOptions extends Extent {
  selected: string[];
  /** The channels of the selected cells. */
  sources: ReadonlyMap<channel.Key, channel.Payload>;
  /** The channels with each name that was looked up. */
  named: ReadonlyMap<string, channel.Payload[]>;
}

// A cell, and which of the rows or columns along the fill holds it.
interface Place {
  cell: table.Cell;
  index: number;
  count: number;
}

interface Step {
  /** Where the cell goes, counted from the start of the block. */
  to: number;
  /** The cell of the block that it repeats. */
  from: number;
  cycle: number;
}

const stepsOf = (length: number, count: number): Step[] =>
  Array.from({ length: Math.abs(count) }, (_, i) => {
    const from = i % length;
    const cycle = Math.floor(i / length) + 1;
    return count > 0
      ? { to: length + i, from, cycle }
      : { to: -1 - i, from: length - 1 - from, cycle: -cycle };
  });

/** @returns the channels that the selected cells hold. */
export const sourcesOf = (t: table.Table, selected: string[]): channel.Key[] => {
  const held = new Set(selected);
  const keys = t.rows
    .flatMap(({ cells }) => cells)
    .filter(({ key }) => held.has(key))
    .flatMap(({ config }) => [...Cell.channelsOf(config).values()]);
  return unique.unique(keys).filter((key) => key !== 0);
};

interface Continued
  extends Pick<Plan, "names" | "missing">, Pick<PlannedCell, "labels"> {
  config: Cell.Config;
}

// continueChannels gives each slot of a config the one channel whose name fits, and
// clears a slot with none or several.
const continueChannels = (
  config: Cell.Config,
  fitsOf: (slot: string) => string[],
  { sources, named }: Pick<PlanOptions, "sources" | "named">,
): Continued => {
  const labels: Preview.Label[] = [];
  const names: string[] = [];
  const missing: string[][] = [];
  const next = Cell.mapChannels(config, (key, slot) => {
    if (key === 0) return 0;
    const source = sources.get(key);
    const fits = fitsOf(slot);
    if (source != null && fits.length === 1 && fits[0] === source.name) {
      labels.push({ text: source.name });
      return key;
    }
    names.push(...fits);
    if (fits.some((name) => !named.has(name))) return 0;
    // A deleted channel has no name to continue, so nothing fits.
    const kind = source == null ? null : Channel.valueKindOf(source);
    const found = fits
      .flatMap((name) => named.get(name) ?? [])
      .filter((ch) => Channel.valueKindOf(ch) === kind);
    if (found.length === 1) {
      labels.push({ text: found[0].name });
      return found[0].key;
    }
    const text = found.length === 0 ? "No channel" : `${found.length} channels fit`;
    // A control can miss both of its channels, and one label tells it.
    if (!labels.some((label) => label.text === text))
      labels.push({ text, empty: true });
    if (fits.length > 0) missing.push(fits);
    return 0;
  });
  return { config: next, labels, names, missing };
};

// addLike adds the rows or columns that a fill needs past the end of the table. Each
// one has the look of the one it repeats.
const addLike = (t: table.Table, dir: direction.Direction, likes: number[]): Growth => {
  const actions: table.Action[] = [];
  let grown = t;
  for (const like of likes) {
    const added = insert(grown, dir, { like, clear: clearCopy });
    actions.push(...added);
    grown = after(grown, added);
  }
  return { actions, grown };
};

// linesOf returns the lines of a cell that repeats another. An outer line of the table
// does not repeat, and stays at the edge.
const linesOf = (
  source: Place,
  target: Place,
  direction: direction.Direction,
): table.Borders => {
  const borders = { ...source.cell.borders };
  const { first, last } = ENDS[direction];
  for (const [side, isOuter] of [
    [first, ({ index }: Place) => index === 0],
    [last, ({ index, count }: Place) => index === count - 1],
  ] as const) {
    if (!isOuter(source) && !isOuter(target)) continue;
    delete borders[side];
    const line = target.cell.borders[side];
    if (isOuter(target) && line != null) borders[side] = line;
  }
  return borders;
};

/**
 * @returns what a fill of a selected block does to a table, or null when the selection
 * is no block. It repeats the cells of the block, with their format, and adds the rows
 * or columns it needs at the end. Names and texts continue as {@link namesAfter} and
 * {@link textAfter} do. A cell gets a channel only when exactly one with the same kind
 * of values has a name that fits.
 */
export const planOf = (t: table.Table, options: PlanOptions): Plan | null => {
  const { direction: dir, count, selected, sources } = options;
  const block = blockOf(layoutOf(t), selected);
  if (block == null || count === 0) return null;
  const { start, end } = block;
  const across = dir === "y" ? "x" : "y";
  const length = end[dir] - start[dir] + 1;
  const at = (lane: number, along: number): xy.XY =>
    dir === "y" ? { x: lane, y: along } : { x: along, y: lane };
  const steps = stepsOf(length, count).filter(({ to }) => start[dir] + to >= 0);

  const sizeOf = ({ rows, columns }: table.Table): number =>
    dir === "y" ? rows.length : columns.length;
  const size = sizeOf(t);
  const { actions: added, grown } = addLike(
    t,
    dir,
    steps.flatMap(({ to, from }) =>
      start[dir] + to >= size ? [start[dir] + from] : [],
    ),
  );

  const names = new Set<string>();
  const missing = new Map<string, string[]>();
  const cells: PlannedCell[] = [];
  const copies: Copy[] = [];
  const merges = Merge.mergesOf(t);
  const chosen = new Set(selected);
  const copied: Merge.Copied[] = [];

  for (let lane = start[across]; lane <= end[across]; lane++) {
    const line = Array.from({ length }, (_, i) => {
      const { x, y } = at(lane, start[dir] + i);
      return t.rows[y].cells[x];
    });
    const held = line.map(({ config }) => Cell.channelsOf(config));
    const namesIn = (slot: string): (string | null)[] =>
      held.map((channels) => sources.get(channels.get(slot) ?? 0)?.name ?? null);
    const texts = line.map(({ config }) => Cell.textOf(config));
    for (const { to, from, cycle } of steps) {
      const { x, y } = at(lane, start[dir] + to);
      const target = grown.rows[y].cells[x];
      const source = line[from];
      const continued = continueChannels(
        source.config,
        (slot) => namesAfter(namesIn(slot), from, cycle),
        options,
      );
      const { labels } = continued;
      continued.names.forEach((name) => names.add(name));
      continued.missing.forEach((fits) => missing.set(fits.join(), fits));
      const text = textAfter(texts, from, cycle);
      const config = Cell.setText(continued.config, text);
      if (labels.length === 0 && text !== "") labels.push({ text });

      cells.push({ x, y, key: target.key, labels });
      // A column never grows past the one that it repeats, whose width a person set.
      const { size: like } = t.columns[at(lane, start[dir] + from).x];
      const { minWidth = 0 } = Cell.REGISTRY[config.variant];
      const merged = merges.get(source.key);
      const isWhole = merged?.cells.every((key) => chosen.has(key)) === true;
      copied.push({ mark: isWhole ? merged?.mark : undefined, copy: cycle });
      copies.push({
        x,
        y,
        config,
        fillColor: source.fillColor,
        align: source.align,
        borders: linesOf(
          { cell: source, index: start[dir] + from, count: size },
          { cell: target, index: start[dir] + to, count: sizeOf(grown) },
          dir,
        ),
        width: Math.min(minWidth, like),
      });
    }
  }
  const marks = Merge.remark(
    copied,
    (mark) => t.rows.flatMap((row) => row.cells.filter((c) => c.merge === mark)).length,
  );
  const placed = place(
    grown,
    copies.map((copy, i) => ({ ...copy, merge: marks[i] })),
  );
  return {
    actions: [...added, ...placed],
    grown,
    merges: merges.size === 0 ? merges : Merge.mergesOf(after(grown, placed)),
    cells,
    names: [...names],
    missing: [...missing.values()],
  };
};
