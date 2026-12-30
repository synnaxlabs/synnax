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

import { Borders } from "@/table/borders";
import { setCellAlign, setCellFillColor } from "@/table/format";
import { type Need, widen } from "@/table/sizing";

/** What a cell takes from another one, and where that cell is. */
export interface Copy extends xy.XY, Omit<table.Cell, "key">, Need {}

/**
 * @returns the actions that write copies over cells of a table: the content and the
 * format. A column widens to what its copies need.
 */
export const place = (
  { rows, columns }: Pick<table.Table, "rows" | "columns">,
  copies: Copy[],
): table.Action[] => {
  const borders = new Map<string, table.Borders>();
  const contents = copies.flatMap(({ x, y, config, fillColor, align, borders: b }) => {
    const { key: row, cells } = rows[y];
    const { key } = cells[x];
    borders.set(key, b);
    return [
      table.setCell({ cell: { key, config } }),
      ...setCellFillColor(row, cells[x], fillColor),
      ...setCellAlign(row, cells[x], align),
    ];
  });
  return [...contents, ...widen(columns, copies), ...Borders.replace(rows, borders)];
};
