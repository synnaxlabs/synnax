// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { framer, panel, project, table } from "@synnaxlabs/client";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Table } from "@/feature/table";
import {
  client,
  createCellGrid,
  createPreloadedState,
  preloadTab,
  renderTable,
  STUB_REGISTRY,
} from "@/feature/table/testutil";
import {
  createControlRegistry,
  inPointer,
  POINTER_REGISTRY,
} from "@/platform/vis/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { createTestClientWithGrants, type Grants } from "@/testutil";

const { Content } = Table.TABS[table.TYPE_RESOURCE_ID.type];

await preloadTab();

const EDIT: Grants = {
  retrieve: [panel.TYPE_RESOURCE_ID, project.TYPE_RESOURCE_ID, table.TYPE_RESOURCE_ID],
  update: [table.TYPE_RESOURCE_ID],
};

describe("Table view menu", () => {
  const renderView = async () => {
    const { key, store } = await renderTable(inPointer(Content), {
      table: createCellGrid(),
      preloadedState: (key) => createPreloadedState(key, { editable: false }),
      additionalRegistry: {
        ...POINTER_REGISTRY,
        ...createControlRegistry(),
        ...STUB_REGISTRY,
      },
    });
    const choose = async (item: string): Promise<void> => {
      fireEvent.contextMenu(await screen.findByText("Cell A"));
      fireEvent.click(await screen.findByText(item));
    };
    const state = () => documentIn(store.getState()[Session.Table.SLICE_NAME], key);
    return { choose, state };
  };

  it("shows and hides the indicators", async () => {
    const { choose } = await renderView();
    await choose("Show indicators");
    // "A" is the letter of the first column.
    expect(await screen.findByText("A")).toBeDefined();
    await choose("Hide indicators");
    await waitFor(() => expect(screen.queryByText("A")).toBeNull());
  });

  it("moves the table to the top left and back to the center", async () => {
    const { choose, state } = await renderView();
    await choose("Align table to top left");
    await waitFor(() => expect(state()?.position).toBe("top_left"));
    await choose("Center table");
    await waitFor(() => expect(state()?.position).toBe("center"));
  });
});

describe("Table control menu", () => {
  const openMenu = async (grants: Grants): Promise<void> => {
    await renderTable(inPointer(Content), {
      as: await createTestClientWithGrants(client, grants),
      table: createCellGrid(),
      preloadedState: (key) => createPreloadedState(key, { editable: false }),
      additionalRegistry: {
        ...POINTER_REGISTRY,
        ...createControlRegistry(1),
        ...STUB_REGISTRY,
      },
    });
    fireEvent.contextMenu(await screen.findByText("Cell A"));
    // Both items resolve a permission query, so the edit item proves the menu settled.
    await screen.findByText("Enable editing");
  };

  it("offers control to a user who can command", async () => {
    await openMenu({ ...EDIT, create: [framer.TYPE_RESOURCE_ID] });
    expect(await screen.findByText("Take control")).toBeDefined();
  });

  it("offers no control to a user who cannot command", async () => {
    await openMenu(EDIT);
    expect(screen.queryByText("Take control")).toBeNull();
  });
});
