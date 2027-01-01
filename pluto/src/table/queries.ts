// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type project, table } from "@synnaxlabs/client";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { deep, id, map, primitive, verbs, type xy } from "@synnaxlabs/x";
import { useEffect } from "react";

import { Flux } from "@/flux";
import { Synnax } from "@/synnax";
import { Cell } from "@/table/cells";
import { formatOf } from "@/table/format";
import { findCellPosition, layoutOf } from "@/table/layout";
import { marksOf } from "@/table/merge/merge";
import { readRows } from "@/table/readRows";
import { Scope } from "@/table/scope";
import { isWhole } from "@/table/window";

const RESOURCE_NAME = "table";
const PLURAL_RESOURCE_NAME = "tables";

export type RetrieveQuery = table.RetrieveSingleParams;

export const {
  use,
  useEnsure,
  useTombstone,
  useRead: useReadBase,
  createSelector,
} = Flux.createRetrieve<RetrieveQuery, table.Table>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query }) => await client.tables.retrieve(query.key),
  onChange: ({ client, query }, handler) =>
    client.tables.watch(query.key).onChange(handler),
  getCached: ({ client, query }) => client.tables.watch(query.key).getCached(),
  awaitCreation: true,
});

export type RetrieveMultipleQuery = {
  keys: table.Key[];
};

export const { use: useMultiple, useResult: useResultMultiple } = Flux.createRetrieve<
  RetrieveMultipleQuery,
  table.Table[]
>({
  name: PLURAL_RESOURCE_NAME,
  retrieve: async ({ client, query: { keys } }) => await client.tables.retrieve(keys),
  onChange: ({ client, query: { keys } }, handler) =>
    client.tables.watch(keys).onChange(handler),
  getCached: ({ client, query: { keys } }) => client.tables.watch(keys).getCached(),
});

export interface KeyParams {
  key: table.Key;
}

/** @returns the whole table. The caller renders again on every change to it. */
export const useCurrent = Scope.bindHook(createSelector((t) => t));

export const useName = Scope.bindHook(createSelector(({ name }) => name));

export const useProject = Scope.bindHook(createSelector(({ project }) => project));

// Value equality keeps the layout's reference stable across edits that change only a
// cell config.
export const useRows = Scope.bindHook(createSelector(layoutOf, deep.equal));

export const useColumns = Scope.bindHook(createSelector(({ columns }) => columns));

// Value equality keeps the reference stable across edits that change only a cell config
// or a size, so they redraw no line.
export const useFormats = Scope.bindHook(createSelector(formatOf, deep.equal));

export interface CopyParams extends KeyParams {
  selected: string[];
}

export interface CopyRead extends Pick<
  table.ReadoutCellConfig,
  "channel" | "precision" | "notation" | "units" | "enumeration"
> {
  key: string;
  /** The cells that show the value. */
  cells: string[];
}

export interface CopySources {
  /** The cells that are always on the page, which draw their values. */
  drawn: string[];
  /** The values of the cells that can be off the page. */
  reads: CopyRead[];
}

const copySourcesIn = (
  { rows }: table.Table,
  { selected }: Omit<CopyParams, "key">,
): CopySources => {
  if (selected.length === 0) return { drawn: [], reads: [] };
  const keys = new Set(selected);
  const isAllDrawn = isWhole(rows);
  const drawn: string[] = [];
  const reads = new Map<string, CopyRead>();
  for (const { cells } of rows)
    for (const { key: cell, config } of cells) {
      if (!keys.has(cell) || Cell.textOf(config) != null) continue;
      if (isAllDrawn || config.variant !== "readout" || Cell.staysMounted(config)) {
        drawn.push(cell);
        continue;
      }
      const { channel, precision, notation, enumeration } = config;
      // The name of a value goes by the number that was recorded.
      const units = enumeration == null ? config.units : "";
      const key = [channel, precision, notation, enumeration, units].join(" ");
      const read = reads.get(key);
      if (read != null) read.cells.push(cell);
      else
        reads.set(key, {
          key,
          channel,
          precision,
          notation,
          units,
          enumeration,
          cells: [cell],
        });
    }
  return { drawn, reads: [...reads.values()] };
};

/** @returns where a copy gets the values that the configs of its cells do not hold. */
export const useCopySources = Scope.bindHook(
  createSelector<CopySources, CopyParams>(copySourcesIn, deep.equal),
);

// The columns of the cells of a row that stay on the page.
const keptOf = readRows(({ cells }) =>
  cells.flatMap(({ config }, x) => (Cell.staysMounted(config) ? [x] : [])),
);

const keptIn = (t: table.Table): xy.XY[] =>
  keptOf(t).flatMap((columns, y) => columns.map((x) => ({ x, y })));

/** @returns the places of the cells that stay on the page out of view. */
export const useKept = Scope.bindHook(
  createSelector<xy.XY[], KeyParams>(keptIn, deep.equal),
);

/** Readouts that lose their data the same way. */
export interface ReadoutGroup extends Pick<
  table.ReadoutCellConfig,
  "channel" | "stalenessTimeout" | "enumeration"
> {
  key: string;
  cells: string[];
}

const rowGroupsOf = readRows(({ cells }) => {
  const groups = new Map<string, ReadoutGroup>();
  for (const { key: cell, config } of cells) {
    if (config.variant !== "readout" || primitive.isZero(config.channel)) continue;
    const { channel, stalenessTimeout, enumeration } = config;
    const key = [channel, stalenessTimeout, enumeration].join(" ");
    const group = groups.get(key);
    if (group != null) group.cells.push(cell);
    else
      groups.set(key, { key, channel, stalenessTimeout, enumeration, cells: [cell] });
  }
  return [...groups.values()];
});

const readoutGroupsIn = (t: table.Table): ReadoutGroup[] =>
  [...Map.groupBy(rowGroupsOf(t).flat(), ({ key }) => key).values()].map((parts) => ({
    ...parts[0],
    cells: parts.flatMap(({ cells }) => cells),
  }));

/** @returns the readouts of the table that have a channel, in groups. */
export const useReadoutGroups = Scope.bindHook(
  createSelector<ReadoutGroup[], KeyParams>(readoutGroupsIn, deep.equal),
);

const ROW_READERS = [layoutOf, formatOf, marksOf, keptOf, rowGroupsOf];

const usePrepareBase = ({ key }: KeyParams): void => {
  const client = Synnax.use();
  useEffect(
    () =>
      client?.tables.onPrepare(async ({ rows }, slicer) => {
        for (const row of rows)
          for (const read of ROW_READERS) {
            read({ rows: [row] });
            await slicer.pause();
          }
      }, key),
    [client, key],
  );
};

/**
 * Reads the rows of a large edit from another client a few at a time, before the edit
 * shows. The task that shows the edit then reads no row.
 */
export const usePrepare = Scope.bindHook(usePrepareBase);

export const useGridlines = Scope.bindHook(
  createSelector(({ gridlines }) => gridlines),
);

export interface CellParams extends KeyParams {
  cellKey: string;
}

export interface RowCellParams extends CellParams {
  /** The key of the row that holds the cell. */
  row: string;
}

const rowOf = (rows: table.Row[], cellKey: string): table.Row | undefined =>
  rows.find((r) => r.cells.some((c) => c.key === cellKey));

const cellIn = (
  rows: table.Row[],
  { row, cellKey }: Pick<RowCellParams, "row" | "cellKey">,
): table.Cell | undefined =>
  rows.find((r) => r.key === row)?.cells.find((c) => c.key === cellKey);

export interface RowParams extends KeyParams {
  /** The key of the row. */
  row: string;
}

/**
 * @returns the cells of a row in order, or undefined when no row has the key. The
 * caller renders again only on a change to one of them.
 */
export const useRowCells = Scope.bindHook(
  createSelector<table.Cell[] | undefined, RowParams>(
    ({ rows }, { row }) => rows.find(({ key }) => key === row)?.cells,
  ),
);

const useRowOf = Scope.bindHook(
  createSelector<string | undefined, CellParams>(
    ({ rows }, { cellKey }) => rowOf(rows, cellKey)?.key,
  ),
);

const useDocumentCellForm = Flux.createDocumentForm<
  table.Key,
  table.Table,
  typeof Cell.configZ,
  RowCellParams
>({
  name: "table cell",
  schema: Cell.configZ,
  domain: (client) => client.tables,
  useEnsure,
  toValues: ({ rows }, query) => cellIn(rows, query)?.config,
  pathOf: ({ row, cellKey }) => ["rows", row, "cells", cellKey, "config"],
});

const useCellFormBase = (query: CellParams) =>
  useDocumentCellForm({ query: { ...query, row: useRowOf(query) ?? "" } });

/** A form over one cell's config in the cached table. */
export const useCellForm = Scope.bindHook(useCellFormBase);

const NO_CONFIGS = new Map<string, Cell.Config>();

export interface CellsParams extends KeyParams {
  cellKeys: string[];
}

// useCells returns a Map<cellKey, Cell.Config> for the given cellKeys, omitting keys
// that don't resolve to a cell. The map preserves caller-provided key order; consumers
// that need positional iteration should iterate cellKeys and look up via the map.
export const useCells = Scope.bindHook(
  createSelector<Map<string, Cell.Config>, CellsParams>(({ rows }, { cellKeys }) => {
    if (cellKeys.length === 0) return NO_CONFIGS;
    const configs = new Map<string, Cell.Config>();
    for (const row of rows) for (const c of row.cells) configs.set(c.key, c.config);
    const result = new Map<string, Cell.Config>();
    for (const cellKey of cellKeys) {
      const cell = configs.get(cellKey);
      if (cell != null) result.set(cellKey, cell);
    }
    return result;
  }, map.equal),
);

/** @returns a function that reads the table as it is now, for an edit to act on. */
export const useRead = Scope.bindHook(useReadBase);

// useSetChanged returns a function that lists the actions writing only the fields of
// each cell config that differ between base and next. A cell that no row holds yields
// none.
const useSetChangedBase = ({
  key,
}: KeyParams): ((
  changes: Array<Omit<table.SetChangedArgs, "row">>,
) => table.Action[]) => {
  const getCurrent = useRead({ key });
  return (changes) => {
    const rows = new Map(
      getCurrent()?.rows.flatMap(({ key, cells }) => cells.map((c) => [c.key, key])),
    );
    return changes.flatMap((c) => {
      const row = rows.get(c.key);
      return row == null ? [] : table.setChanged({ ...c, row });
    });
  };
};

export const useSetChanged = Scope.bindHook(useSetChangedBase);

export type DeleteParams = table.Key | table.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.tables.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});

export interface CreateParams extends table.New {
  project: project.Key;
}

const createDefaultLayout = (): Pick<table.New, "rows" | "columns"> => {
  const config = Cell.defaultConfig("text");
  const cells = () => [
    { key: id.create(), config },
    { key: id.create(), config },
  ];
  return { rows: [{ cells: cells() }, { cells: cells() }], columns: [{}, {}] };
};

const { useUpdate: useCreateBase } = Flux.createUpdate<CreateParams, table.Table>({
  name: RESOURCE_NAME,
  verbs: verbs.CREATE,
  update: async ({ client, data, onOptimisticComplete }) =>
    await client.tables.create(data, {
      renameIfTaken: true,
      onOptimistic: async ([optimistic]) => await onOptimisticComplete(optimistic),
    }),
});

const withDefaultLayout = (data: CreateParams): CreateParams =>
  (data.rows?.length ?? 0) === 0 && (data.columns?.length ?? 0) === 0
    ? { ...data, ...createDefaultLayout() }
    : data;

// useCreate creates a new table. If the caller passes no rows or columns, the table
// opens with a 2x2 grid of empty text cells so the user lands on a usable starter
// layout instead of a blank canvas.
export const useCreate: typeof useCreateBase = (args) => {
  const base = useCreateBase(args);
  const baseRef = useSyncedRef(base);
  const update: typeof base.update = (data, opts) =>
    baseRef.current.update(withDefaultLayout(data), opts);
  const updateAsync: typeof base.updateAsync = (data, opts) =>
    baseRef.current.updateAsync(withDefaultLayout(data), opts);
  return { ...base, update, updateAsync };
};

export interface UseRenameParams {
  key: table.Key;
  name: string;
}

export const { useUpdate: useRename } = Flux.createUpdate<UseRenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.tables.rename(key, name);
    return data;
  },
});

const useCellPositionBase = ({ key, cellKey }: CellParams): xy.XY | null => {
  const rows = useRows({ key });
  return findCellPosition(rows, cellKey);
};

export const useCellPosition = Scope.bindHook(useCellPositionBase);
