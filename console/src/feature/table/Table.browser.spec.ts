// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, framer, panel, project, table } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Channel } from "@synnaxlabs/pluto";
import { id } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { createElement, type DragEvent, type ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Table } from "@/feature/table";
import {
  client,
  configOf,
  createCellGrid,
  createPreloadedState,
  preloadTab,
  renderTable,
  STUB_REGISTRY,
} from "@/feature/table/testutil";
import { findLastButton } from "@/platform/modals/testutil";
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

describe("Table channel drop", () => {
  const dropOnFirstCell = async () => {
    const channel = await client.channels.create({
      name: `drop_${id.create()}`,
      dataType: DataType.FLOAT64,
      virtual: true,
    });
    const Source = (): ReactElement => {
      const { startDrag } = Haul.useDrag({ type: "test-source" });
      return createElement("button", {
        "aria-label": "Drag channel",
        onDragStart: (event: DragEvent) =>
          startDrag({
            event,
            items: [Channel.createHaulItem(channel.key)],
            preview: null,
          }),
      });
    };
    const WithSource = (): ReactElement =>
      createElement(
        Haul.Provider,
        null,
        createElement(Source),
        createElement("div", { style: { height: 300 } }, createElement(Content)),
      );
    const { key, store } = await renderTable(inPointer(WithSource), {
      table: createCellGrid(),
      preloadedState: (key) => createPreloadedState(key),
      additionalRegistry: {
        ...POINTER_REGISTRY,
        ...createControlRegistry(),
        ...STUB_REGISTRY,
      },
    });
    const cell = await screen.findByText("Cell A");
    const dataTransfer = new DataTransfer();
    fireEvent.dragStart(screen.getByLabelText("Drag channel"), { dataTransfer });
    fireEvent.dragEnter(cell, { dataTransfer });
    fireEvent.dragOver(cell, { dataTransfer });
    fireEvent.drop(cell, { dataTransfer });
    await screen.findByText("Cell A1 loses its text.");
    const config = async () => configOf(await client.tables.retrieve(key), "a");
    const state = () => documentIn(store.getState()[Session.Table.SLICE_NAME], key);
    return { channel, config, state };
  };

  it("asks before a channel replaces text, then selects its cell", async () => {
    const { channel, config, state } = await dropOnFirstCell();
    expect(await config()).toMatchObject({ value: "Cell A" });
    fireEvent.click(findLastButton("Replace"));
    await waitFor(async () =>
      expect(await config()).toMatchObject({
        variant: "readout",
        channel: channel.key,
      }),
    );
    await waitFor(() => expect(state()?.selectedCells).toEqual(["a"]));
  });

  it("keeps the text when the user cancels", async () => {
    const { config, state } = await dropOnFirstCell();
    fireEvent.click(findLastButton("Cancel"));
    await waitFor(() =>
      expect(screen.queryByText("Cell A1 loses its text.")).toBeNull(),
    );
    expect(await config()).toMatchObject({ value: "Cell A" });
    expect(state()?.selectedCells).toEqual([]);
  });
});

describe("Table paste of a list of channel names", () => {
  // Pastes the names of two channels on the first cell, as a spreadsheet writes them.
  const pasteOnFirstCell = async () => {
    const channels = await client.channels.create(
      ["a", "b"].map((name) => ({
        name: `paste_${name}_${id.create()}`,
        dataType: DataType.FLOAT64,
        virtual: true,
      })),
    );
    const { key, store } = await renderTable(inPointer(Content), {
      table: createCellGrid(),
      preloadedState: (key) => createPreloadedState(key),
      additionalRegistry: {
        ...POINTER_REGISTRY,
        ...createControlRegistry(),
        ...STUB_REGISTRY,
      },
    });
    const cell = await screen.findByText("Cell A");
    fireEvent.mouseDown(cell);
    fireEvent.mouseUp(cell);
    fireEvent.click(cell);
    const state = () => documentIn(store.getState()[Session.Table.SLICE_NAME], key);
    await waitFor(() => expect(state()?.selectedCells).toEqual(["a"]));
    const clipboardData = new DataTransfer();
    clipboardData.setData("text/plain", channels.map(({ name }) => name).join("\r\n"));
    const init = { clipboardData, bubbles: true, cancelable: true };
    cell.dispatchEvent(new ClipboardEvent("paste", init));
    await screen.findByText("Paste 2 channels?");
    const config = async () => configOf(await client.tables.retrieve(key), "a");
    return { key, channels, config };
  };

  it("says what the channels replace, and puts them in", async () => {
    const { channels, config } = await pasteOnFirstCell();
    expect(screen.getByText("Cell A1 loses its text.")).toBeDefined();
    fireEvent.click(findLastButton("Channels"));
    await waitFor(async () =>
      expect(await config()).toMatchObject({
        variant: "readout",
        channel: channels[0].key,
      }),
    );
  });

  it("asks again when what the channels replace changes during the question", async () => {
    const { key, channels, config } = await pasteOnFirstCell();
    const empty = table.cellConfigZ.parse({ variant: "text" });
    await client.tables.dispatch(
      key,
      table.setCell({ cell: { key: "a", config: empty } }),
    );
    await waitFor(() => expect(screen.queryByText("Cell A")).toBeNull());
    fireEvent.click(findLastButton("Channels"));
    await waitFor(() =>
      expect(screen.queryByText("Cell A1 loses its text.")).toBeNull(),
    );
    await screen.findByText("Paste 2 channels?");
    expect(await config()).toMatchObject({ variant: "text" });
    fireEvent.click(findLastButton("Channels"));
    await waitFor(async () =>
      expect(await config()).toMatchObject({ channel: channels[0].key }),
    );
  });

  it("keeps the names as text", async () => {
    const { channels, config } = await pasteOnFirstCell();
    fireEvent.click(findLastButton("Text"));
    await waitFor(async () =>
      expect(await config()).toMatchObject({
        variant: "text",
        value: channels[0].name,
      }),
    );
  });

  it("changes nothing when the user cancels", async () => {
    const { config } = await pasteOnFirstCell();
    fireEvent.click(findLastButton("Cancel"));
    await waitFor(() => expect(screen.queryByText("Paste 2 channels?")).toBeNull());
    expect(await config()).toMatchObject({ value: "Cell A" });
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

  it("says how to edit while the table holds control", async () => {
    await openMenu({ ...EDIT, create: [framer.TYPE_RESOURCE_ID] });
    fireEvent.click(await screen.findByText("Take control"));
    const edit = await screen.findByRole("button", { name: "Enable editing" });
    await waitFor(() => expect(edit.getAttribute("aria-disabled")).toBe("true"));
    fireEvent.pointerOver(edit, { pointerType: "mouse" });
    expect((await screen.findByRole("tooltip")).textContent).toBe(
      "Release control to edit",
    );
  });

  it("says on the edit menu item how to edit while the table holds control", async () => {
    await openMenu({ ...EDIT, create: [framer.TYPE_RESOURCE_ID] });
    fireEvent.click(await screen.findByText("Take control"));
    const button = await screen.findByRole("button", { name: "Enable editing" });
    await waitFor(() => expect(button.getAttribute("aria-disabled")).toBe("true"));
    expect(button.getAttribute("aria-description")).toBe("Release control to edit");
    fireEvent.contextMenu(screen.getByText("Cell A"));
    const edit = await screen.findByRole("menuitem", { name: "Enable editing" });
    expect(edit.getAttribute("aria-disabled")).toBe("true");
    expect(edit.getAttribute("aria-description")).toBe("Release control to edit");
    fireEvent.pointerOver(edit, { pointerType: "mouse" });
    expect((await screen.findByRole("tooltip")).textContent).toBe(
      "Release control to edit",
    );
  });

  it("offers no control to a user who cannot command", async () => {
    await openMenu(EDIT);
    expect(screen.queryByText("Take control")).toBeNull();
  });
});
