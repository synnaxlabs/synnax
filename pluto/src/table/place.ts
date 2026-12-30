// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import type { xy } from "@synnaxlabs/x";

import { after } from "@/table/after";
import { Borders } from "@/table/borders";
import { setCellLook, setCellMerge } from "@/table/format";
import { Merge } from "@/table/merge";
import { type Need, widen } from "@/table/sizing";

/** What a cell takes from another one, and where that cell is. */
export interface Copy extends xy.XY, Omit<table.Cell, "key">, Need {}

/**
 * @returns the actions that write copies over cells of a table: the content, the
 * format, and the mark of a merged cell. A column widens to what its copies need.
 */
export const place = (t: table.Table, copies: Copy[]): table.Action[] => {
  const { rows, columns } = t;
  const borders = new Map<string, table.Borders>();
  const contents = copies.flatMap((copy) => {
    const { key: row, cells } = rows[copy.y];
    const cell = cells[copy.x];
    borders.set(cell.key, copy.borders);
    return [
      table.setCell({ cell: { key: cell.key, config: copy.config } }),
      ...setCellLook(row, cell, copy),
      ...setCellMerge(row, cell, copy.merge),
    ];
  });
  const before = Merge.mergesOf(t);
  const isMerged = before.size > 0 || copies.some(({ merge }) => merge != null);
  // A copy can also split a merged cell, which then hides no line.
  const merges = isMerged ? Merge.mergesOf(after(t, contents)) : before;
  const needs = copies.map(({ x, y, width }) =>
    Merge.needOf(merges, columns, rows[y].cells[x].key, { x, width }),
  );
  return [
    ...contents,
    ...widen(columns, needs),
    ...Borders.replace(rows, merges, borders),
  ];
};
