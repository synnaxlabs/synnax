// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type color as clientColor,
  type connection,
  type Synnax as Client,
  table as clientTable,
  type table,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { MAIN_WINDOW } from "@synnaxlabs/drift";
import { Panel as PlutoPanel, Synnax, Table as PTable } from "@synnaxlabs/pluto";
import { aether } from "@synnaxlabs/pluto/ether";
import { color, id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, render } from "@testing-library/react";
import type { ComponentType, ReactElement } from "react";
import * as z from "zod";

import { Table } from "@/feature/table";
import { Modals } from "@/platform/modals";
import { createResourceTab, focusTab, primePanel } from "@/platform/panel/testutil";
import { Session } from "@/session";
import {
  type ConsolePreloadedState,
  createConsoleWrapper,
  renderEnsured,
} from "@/testutil";

export const client = createTestClient();

const TAB = Table.TABS[clientTable.TYPE_RESOURCE_ID.type];

/** The lazily loaded toolbar of a table tab. */
export const TabToolbar = TAB.Toolbar;

/**
 * Loads the lazy tab content and toolbar. Await it at the top level of a spec file, so
 * the cold load runs while the file imports, which no timeout bounds.
 */
export const preloadTab = async (): Promise<void> => {
  await Promise.all([TAB.Content.preload(), TAB.Toolbar.preload()]);
};

let projectKey: string | undefined;
export const project = async (): Promise<string> =>
  (projectKey ??= (await client.projects.create({ name: id.create() })).key);

type CellInput = z.input<typeof clientTable.cellConfigZ>;

/** The key of the row that createCellRow builds. */
export const ROW_KEY = "r0";

// createCellRow builds a table body with one row that holds a cell per entry of
// configs, keyed by the entry key, and a column per cell.
export const createCellRow = (
  configs: Record<string, CellInput>,
  fills: Record<string, clientColor.Ref> = {},
): Pick<table.New, "rows" | "columns"> => {
  const cells = Object.entries(configs).map(([key, config]) => ({
    key,
    config,
    fillColor: fills[key],
    borders: {},
  }));
  return {
    rows: [{ key: ROW_KEY, size: 36, cells }],
    columns: cells.map(() => ({ size: 72 })),
  };
};

// createCellGrid builds a two-cell text table body: cells "a" and "b" in one row.
export const createCellGrid = (): Pick<table.New, "rows" | "columns"> =>
  createCellRow(
    {
      a: { variant: "text", value: "Cell A", level: "h5" },
      b: { variant: "text", value: "Cell B", level: "h5" },
    },
    {
      a: { type: "fixed", value: color.construct("#ff0000") },
      b: { type: "fixed", value: color.construct("#00ff00") },
    },
  );

/** @returns the cell with the key, or undefined when no row holds it. */
export const cellOf = (t: table.Table, key: string): table.Cell | undefined =>
  t.rows.flatMap((r) => r.cells).find((c) => c.key === key);

/** @returns the config of the cell with the key, or undefined when no row holds it. */
export const configOf = (t: table.Table, key: string): table.CellConfig | undefined =>
  cellOf(t, key)?.config;

/** @returns the state of a table. As in the Console, a selection opens Properties. */
export const createPreloadedState = (
  key: string,
  tableState: Partial<Session.Table.State> = {},
): ConsolePreloadedState => {
  const toolbarTab: Session.Table.ToolbarTab =
    (tableState.selectedCells ?? []).length === 0 ? "cells" : "properties";
  const state = { ...Session.Table.ZERO_STATE, toolbarTab, ...tableState };
  return {
    [Session.Table.SLICE_NAME]: {
      ...Session.Table.ZERO_SLICE_STATE,
      windows: { [MAIN_WINDOW]: { [key]: state } },
    },
  };
};

const stubStateZ = z.looseObject({});

class CompositeStub extends aether.Composite<typeof stubStateZ> {
  override schema = stubStateZ;
}

class LeafStub extends aether.Leaf<typeof stubStateZ> {
  override schema = stubStateZ;
}

// The published ether entry exports no worker that the content of a cell draws through.
const CONTENT_WORKERS = [
  "value",
  "StringValue",
  "StateIndicator",
  "Button",
  "Setpoint",
];

/** Stands in for the workers of a table and its cells, which draw nothing in a spec. */
export const STUB_REGISTRY: aether.ComponentRegistry = {
  Table: CompositeStub,
  TableCell: CompositeStub,
  ...Object.fromEntries(CONTENT_WORKERS.map((type) => [type, LeafStub])),
};

export interface RenderTableOptions {
  table?: Partial<table.New>;
  preloadedState?: (key: string) => ConsolePreloadedState;
  /** The client the component renders against; defaults to the root client. */
  as?: Client;
  /** Extra Aether components, for a component that needs the worker. */
  additionalRegistry?: aether.ComponentRegistry;
  /** Selects the panel and its tab, so the table shows. */
  visible?: boolean;
  /** The connection status that the component sees. Defaults to disconnected. */
  connectionStatus?: connection.Status;
}

// renderTable creates a table on the server, mounts Component inside the panel and tab
// scopes of a seeded resource tab (the way the mosaic renders a tab) with the table
// loaded into the Flux cache and a live Modals.Stack, and returns the render result
// plus the Redux store and table key.
export const renderTable = async (
  Component: ComponentType,
  {
    table: overrides,
    preloadedState,
    as = client,
    additionalRegistry,
    visible = false,
    connectionStatus,
  }: RenderTableOptions = {},
) => {
  const created = await client.tables.create({
    project: await project(),
    name: uniqueName("Test Table"),
    ...overrides,
  });
  const { wrapper: Wrapper, store } = await createConsoleWrapper({
    client: as,
    preloadedState: preloadedState?.(created.key),
    additionalRegistry,
  });
  await renderEnsured(Wrapper, PTable.useEnsure, { key: created.key });
  const { panelKey, tabKey } = await createResourceTab(
    client,
    clientTable.resourceID(created.key),
    created.project,
  );
  await primePanel(Wrapper, panelKey);
  if (visible) focusTab(store, panelKey, tabKey);
  const Content = (): ReactElement =>
    connectionStatus == null ? (
      <Component />
    ) : (
      <Synnax.TestProvider client={as} status={connectionStatus}>
        <Component />
      </Synnax.TestProvider>
    );
  // React counts a `use` read as a suspend even when it is cached. A sync act leaves
  // the work it queues unflushed.
  let result!: ReturnType<typeof render>;
  await act(async () => {
    result = render(
      <PlutoPanel.Scope.Provider value={panelKey}>
        <PlutoPanel.TabScope.Provider value={tabKey}>
          <Content />
          <Modals.Stack />
        </PlutoPanel.TabScope.Provider>
      </PlutoPanel.Scope.Provider>,
      { wrapper: Wrapper },
    );
  });
  return { key: created.key, panelKey, tabKey, result, store };
};
