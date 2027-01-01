// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";

import { Flux } from "@/flux";
import { Cell } from "@/table/cells";
import { type CellParams, createSelector, useEnsure } from "@/table/queries";
import { Scope } from "@/table/scope";
import { widenForSteps } from "@/table/steps";

interface RowCellParams extends CellParams {
  /** The key of the row that holds the cell. */
  row: string;
}

const useRowOf = Scope.bindHook(
  createSelector<string | undefined, CellParams>(
    ({ rows }, { cellKey }) =>
      rows.find(({ cells }) => cells.some(({ key }) => key === cellKey))?.key,
  ),
);

const useDocumentForm = Flux.createDocumentForm<
  table.Key,
  table.Table,
  typeof Cell.configZ,
  RowCellParams,
  table.Action
>({
  name: "table cell",
  schema: Cell.configZ,
  domain: (client) => client.tables,
  useEnsure,
  toValues: ({ rows }, { row, cellKey }) =>
    rows.find(({ key }) => key === row)?.cells.find(({ key }) => key === cellKey)
      ?.config,
  pathOf: ({ row, cellKey }) => ["rows", row, "cells", cellKey, "config"],
  preprocess: widenForSteps,
});

const useCellFormBase = (query: CellParams) =>
  useDocumentForm({ query: { ...query, row: useRowOf(query) ?? "" } });

/** A form over one cell's config in the cached table. */
export const useCellForm = Scope.bindHook(useCellFormBase);
