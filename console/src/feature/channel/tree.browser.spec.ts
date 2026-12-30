// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType, impact, lineplot, panel } from "@synnaxlabs/client";
import {
  createTestClient,
  newStoredChannel,
  RoleClients,
} from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { Access } from "@synnaxlabs/pluto";
import { binary } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createElement, Fragment, type ReactElement } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Channel } from "@/feature/channel";
import {
  createFailedCalculation,
  createProgram,
  createVirtualChannel,
  expectGone,
  hostChannels,
  programText,
  readProgram,
  waitForDelete,
} from "@/feature/channel/testutil";
import { ProbeMosaic } from "@/feature/panel/testutil";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { ContextMenu } from "@/platform/context-menu";
import { findLastButton } from "@/platform/modals/testutil";
import {
  createResource,
  findTreeRow,
  findTreeRowIcon,
  HOST_ID,
  openTreeRowContextMenu,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";
import { Session } from "@/session";
import {
  awaitTextEditingElement,
  commitTextEdit,
  createTestClientWithGrants,
  getBySelector,
  resolveFocusedTab,
} from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const Item = Channel.TREE_ITEMS.channel;

const createChannel = async (
  overrides: Partial<channel.Payload> = {},
): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.FLOAT32,
    ...overrides,
  });

// Clients cannot create built-in channels, so this reads one the Core made.
const retrieveBuiltinChannel = async (): Promise<channel.Channel> => {
  const [ch] = await client.channels.retrieve({ builtin: true, limit: 1 });
  assertDefined(ch);
  return ch;
};

/** Renames the tree row named from in the tree, and returns the new name. */
const renameRow = async (from: string, to = uniqueName("renamed")): Promise<string> => {
  await openTreeRowContextMenu(from);
  fireEvent.click(await screen.findByText("Rename"));
  commitTextEdit(await awaitTextEditingElement(), to);
  return to;
};

const renderChannelTree = async (
  host: ReturnType<typeof hostChannels>,
  extra?: ReactElement,
) =>
  await renderLiveTree({
    client,
    root: HOST_ID,
    items: { ...Channel.TREE_ITEMS, ...host },
    extra,
  });

describe("channel/tree", () => {
  describe("haulItems", () => {
    it.each([
      ["regular", async () => await createChannel()],
      ["built-in", retrieveBuiltinChannel],
    ])("hauls a %s channel as a channel item", async (_, find) => {
      const ch = await find();
      const items = Item.haulItems(
        createResource(channel.resourceID(ch.key), ch.name),
        client,
      );
      expect(items).toHaveLength(1);
      expect(items[0].type).toBe("channel");
      expect(items[0].key).toBe(ch.key);
    });
  });

  describe("drag into the layout", () => {
    // A drag carries the plot item only once the plot grant has loaded.
    const PLOT_GRANTED = "plot granted";
    const GrantProbe = (): ReactElement | null =>
      Access.useCreateGranted(lineplot.TYPE_RESOURCE_ID)
        ? createElement("span", null, PLOT_GRANTED)
        : null;
    const layoutWithGrant = createElement(
      Fragment,
      null,
      createElement(GrantProbe),
      createElement(ProbeMosaic, { types: ["lineplot"] }),
    );

    it("should open a plot of a channel dropped on the layout", async () => {
      const ch = await createChannel();
      const { store } = await renderChannelTree(hostChannels(ch), layoutWithGrant);
      await screen.findByText("Create panel");
      await screen.findByText(PLOT_GRANTED);
      await userEvent.dragAndDrop(
        await findTreeRow(ch.name),
        getBySelector(document, ".console-mosaic--empty"),
      );
      const tab = await resolveFocusedTab(store, client);
      if (tab?.variant !== "resource") throw new Error("no plot tab");
      expect(tab.resource.type).toEqual("lineplot");
      const plot = await client.linePlots.retrieve(tab.resource.key);
      expect(plot.channels.y1).toEqual([ch.key]);
    });

    it("should open one plot of every selected channel", async () => {
      const a = await createChannel();
      const b = await createChannel();
      const { store } = await renderChannelTree(hostChannels(a, b), layoutWithGrant);
      await screen.findByText("Create panel");
      await screen.findByText(PLOT_GRANTED);
      fireEvent.click(await findTreeRow(a.name));
      fireEvent.click(await findTreeRow(b.name), { ctrlKey: true });
      await userEvent.dragAndDrop(
        await findTreeRow(b.name),
        getBySelector(document, ".console-mosaic--empty"),
      );
      const tab = await resolveFocusedTab(store, client);
      if (tab?.variant !== "resource") throw new Error("no plot tab");
      const plot = await client.linePlots.retrieve(tab.resource.key);
      expect(plot.channels.y1).toHaveLength(2);
      expect(plot.channels.y1).toEqual(expect.arrayContaining([a.key, b.key]));
      const pan = await client.panels.retrieve(
        Session.Panel.selectSelected(store.getState())!,
      );
      expect(panel.tabs(pan.root)).toHaveLength(1);
    });

    it("should open no plot of a channel a plot cannot draw", async () => {
      const ch = await createChannel({ dataType: DataType.STRING, virtual: true });
      const { store } = await renderChannelTree(hostChannels(ch), layoutWithGrant);
      await screen.findByText("Create panel");
      await screen.findByText(PLOT_GRANTED);
      await userEvent.dragAndDrop(
        await findTreeRow(ch.name),
        getBySelector(document, ".console-mosaic--empty"),
      );
      await expect(
        waitFor(
          () => expect(Session.Panel.selectSelected(store.getState())).toBeDefined(),
          { timeout: 500 },
        ),
      ).rejects.toThrow();
    });
  });

  describe("haulPreview", () => {
    // The preview renders above every provider, so the spec renders it with none.
    const factsOf = (ch: { key: channel.Key; name: string }): string | null => {
      const resource = createResource(channel.resourceID(ch.key), ch.name);
      const preview = Item.haulPreview({
        resource,
        client,
        count: 1,
        resolveColor: () => undefined,
      });
      const { container } = render(preview);
      return container.querySelector(".lyra-haul-preview__facts")?.textContent ?? null;
    };

    it("previews a channel with its data type", async () => {
      const ch = await createChannel({
        dataType: DataType.FLOAT64,
      });
      expect(factsOf(ch)).toBe("float64");
    });

    it("previews a channel missing from the cache by its type name", () => {
      expect(factsOf({ key: 2 ** 20, name: "uncached" })).toBe("Channel");
    });
  });

  describe("onSelect", () => {
    it("creates a line plot for the selection when no plot is focused", async () => {
      const ch = await newStoredChannel(client);
      const proj = await client.projects.create({
        name: uniqueName("proj"),
      });
      const host = hostChannels(ch);
      const { store } = await renderChannelTree(host);
      store.dispatch(Session.Project.select(proj.key));
      fireEvent.doubleClick(await findTreeRow(ch.name));
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource.type).toBe("lineplot");
      const plot = await client.linePlots.retrieve(tab.resource.key);
      expect(plot.name).toBe("Line plot");
      expect(plot.channels.y1).toContain(ch.key);
    });
  });

  describe("tree", () => {
    it("renders channels through the custom item", async () => {
      const ch = await createChannel();
      const host = hostChannels(ch);
      await renderChannelTree(host);
      expect(await screen.findByText(ch.name)).toBeTruthy();
    });

    it("leaves the data type out of the sidebar", async () => {
      const ch = await createChannel({ dataType: DataType.TIMESTAMP });
      await renderChannelTree(hostChannels(ch));
      const row = await screen.findByRole("treeitem", { name: new RegExp(ch.name) });
      expect(within(row).getByText(ch.name)).toBeVisible();
      expect(within(row).getByText("Timestamp")).not.toBeVisible();
    });

    it("renames a channel from the context menu", async () => {
      const ch = await createChannel();
      await renderChannelTree(hostChannels(ch));
      const renamed = await renameRow(ch.name);
      await waitFor(async () =>
        expect((await client.channels.retrieve(ch.key)).name).toBe(renamed),
      );
    });

    it("says why when another channel holds the new name", async () => {
      const taken = await createVirtualChannel(client);
      const ch = await createVirtualChannel(client);
      await renderChannelTree(hostChannels(ch));
      await renameRow(ch.name, taken.name);
      await screen.findByText(`A channel named ${taken.name} already exists`);
      expect(screen.queryByText(/^0\.name/)).toBeNull();
      expect((await client.channels.retrieve(ch.key)).name).toBe(ch.name);
    });

    it("asks before a rename edits a program that names the channel", async () => {
      const ch = await createVirtualChannel(client);
      const program = await createProgram(client, ch.name);
      await renderChannelTree(hostChannels(ch));
      const renamed = await renameRow(ch.name);
      const dialog = await screen.findByRole("dialog");
      await within(dialog).findByText(`Rename channel ${ch.name} to ${renamed}`);
      const edited = await screen.findByRole("region", {
        name: "Text edited to the new name",
      });
      await within(edited).findByText(program.name);
      await waitFor(() =>
        expect(findLastButton("Rename").getAttribute("aria-disabled")).toBeNull(),
      );
      fireEvent.click(findLastButton("Rename"));
      await waitFor(async () => {
        expect((await client.channels.retrieve(ch.key)).name).toBe(renamed);
        expect(await readProgram(client, program)).toBe(programText(renamed));
      });
    });

    it("notes a rename by another viewer while the dialog asks", async () => {
      const ch = await createVirtualChannel(client);
      const program = await createProgram(client, ch.name);
      await renderChannelTree(hostChannels(ch));
      const renamed = await renameRow(ch.name);
      await screen.findByRole("region", { name: "Text edited to the new name" });
      await waitFor(() =>
        expect(findLastButton("Rename").getAttribute("aria-disabled")).toBeNull(),
      );
      const other = uniqueName("other");
      const change = impact.renameChannel(ch.key, other);
      const { token } = await client.impact.plan(change);
      await client.impact.apply(change, { token });
      fireEvent.click(findLastButton("Rename"));
      await screen.findByText("These records changed. Check them again.");
      await waitFor(async () =>
        expect((await client.channels.retrieve(ch.key)).name).toBe(other),
      );
      await within(screen.getByRole("dialog")).findByText(
        `Rename channel ${other} to ${renamed}`,
      );
      await waitFor(() =>
        expect(findLastButton("Rename").getAttribute("aria-disabled")).toBeNull(),
      );
      fireEvent.click(findLastButton("Rename"));
      await waitFor(async () => {
        expect((await client.channels.retrieve(ch.key)).name).toBe(renamed);
        expect(await readProgram(client, program)).toBe(programText(renamed));
      });
    });

    it("shows the old name again when the user cancels the rename", async () => {
      const ch = await createVirtualChannel(client);
      const program = await createProgram(client, ch.name);
      await renderChannelTree(hostChannels(ch));
      const renamed = await renameRow(ch.name);
      await screen.findByRole("region", { name: "Text edited to the new name" });
      expect(await findTreeRow(renamed)).toBeTruthy();
      fireEvent.click(findLastButton("Cancel"));
      expect(await findTreeRow(ch.name)).toBeTruthy();
      expect(screen.queryByText(renamed)).toBeNull();
      expect((await client.channels.retrieve(ch.key)).name).toBe(ch.name);
      expect(await readProgram(client, program)).toBe(programText(ch.name));
    });

    it("shows the rename key on Rename in the menu the tree opens", async () => {
      const ch = await createChannel();
      await renderLiveTree({
        client,
        root: HOST_ID,
        items: { ...Channel.TREE_ITEMS, ...hostChannels(ch) },
        bindings: { [ContextMenu.RENAME_COMMAND]: ["F2"] },
      });
      await openTreeRowContextMenu(ch.name);
      const rename = (await screen.findByText("Rename")).closest("[role='menuitem']");
      if (!(rename instanceof HTMLElement))
        throw new Error("Rename is not a menu item");
      expect(within(rename).getByLabelText("shortcut")).toBeTruthy();
    });

    it("deletes a channel that nothing else uses", async () => {
      const ch = await createChannel();
      await renderChannelTree(hostChannels(ch));
      await openTreeRowContextMenu(ch.name);
      fireEvent.click(await screen.findByText("Delete"));
      await screen.findByRole("dialog", { name: `Delete channel ${ch.name}` });
      await screen.findByText(
        "Deletes the channel and its data. Nothing else uses it. " +
          "This action cannot be undone.",
      );
      await waitForDelete();
      fireEvent.click(findLastButton("Delete"));
      await expectGone(async () => await client.channels.retrieve(ch.key));
    });

    it("opens the calculation editor for a calculated channel", async () => {
      const calc = await createTestCalculatedChannel(client);
      const host = hostChannels(calc);
      await renderChannelTree(host);
      await openTreeRowContextMenu(calc.name);
      const edit = await screen.findByText("Edit calculation");
      await act(async () => fireEvent.click(edit));
      expect(await screen.findByDisplayValue(calc.name)).toBeTruthy();
    });

    it("should show the calculation icon to a reader that cannot read the calculation", async () => {
      const calc = await createTestCalculatedChannel(client);
      const reader = await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID],
      });
      const read = await reader.channels.retrieve(calc.key);
      expect(read.calculated).toBe(true);
      expect(read.payload.calculation).toBeUndefined();
      await renderLiveTree({
        client: reader,
        projectClient: client,
        root: HOST_ID,
        items: { ...Channel.TREE_ITEMS, ...hostChannels(calc) },
      });
      await waitFor(async () =>
        expect(await findTreeRowIcon(calc.name, "calculation")).not.toBeNull(),
      );
    });

    it("should show the message and description of a calculation's status", async () => {
      const { output, description } = await createFailedCalculation(client);
      await renderChannelTree(hostChannels(output));
      const indicator = await waitFor(async () => {
        const icon = await findTreeRowIcon(output.name, "status-concentric");
        assertDefined(icon);
        return icon;
      });
      await userEvent.hover(indicator);
      const tooltip = await screen.findByRole("tooltip");
      await waitFor(() => {
        expect(tooltip.textContent).toContain("Failed to compile calculation");
        expect(tooltip.textContent).toContain(description);
      });
    });

    it("should offer Reload Console", async () => {
      const ch = await createChannel();
      assertDefined(Item.ContextMenu);
      await renderTreeContextMenu(Item.ContextMenu, {
        client,
        resources: [createResource(channel.resourceID(ch.key), ch.name)],
      });
      expect(await screen.findByText("Reload Console")).toBeTruthy();
    });
  });
});

describe("copy properties", () => {
  it("should copy the stored channel as JSON", async () => {
    const writeText = stubClipboardWriteText();
    const ch = await createChannel();
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [createResource(channel.resourceID(ch.key), ch.name)],
    });
    fireEvent.click(await screen.findByText("Copy"));
    fireEvent.click(await screen.findByText("JSON"));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(
        binary.JSON_CODEC.encodeString(ch.payload),
      ),
    );
  });
});

describe("permission to write the channel", () => {
  it("should withhold rename, grouping, and delete from a viewer", async () => {
    const ch = await createChannel();
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client: await roles.get("Viewer"),
      resources: [createResource(channel.resourceID(ch.key), ch.name)],
    });
    expect(await screen.findByText("Copy")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
    expect(screen.queryByText("Move to new folder")).toBeNull();
    expect(screen.queryByText("Delete")).toBeNull();
  });
});
