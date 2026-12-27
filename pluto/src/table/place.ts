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
import { setCellFillColor } from "@/table/format";
import { type Need, widen } from "@/table/sizing";

/** What a cell takes from another one, and where that cell is. */
export interface Copy
  extends xy.XY, Pick<table.Cell, "config" | "fillColor" | "borders">, Need {}

/**
 * @returns the actions that write copies over cells of a table: the content, the fill,
 * and the lines. A column widens to what its copies need.
 */
export const place = (
  { rows, columns }: Pick<table.Table, "rows" | "columns">,
  copies: Copy[],
): table.Action[] => {
  const borders = new Map<string, table.Borders>();
  const contents = copies.flatMap(({ x, y, config, fillColor, borders: lines }) => {
    const { key: row, cells } = rows[y];
    const { key } = cells[x];
    borders.set(key, lines);
    return [
      table.setCell({ cell: { key, config } }),
      ...setCellFillColor(row, cells[x], fillColor),
    ];
  });
  return [...contents, ...widen(columns, copies), ...Borders.replace(rows, borders)];
};
