// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType, impact, query } from "@synnaxlabs/client";
import {
  createTestClient,
  newStoredChannel,
  RoleClients,
} from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { binary } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createElement } from "react";
import { describe, expect, it, vi } from "vitest";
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
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { ContextMenu } from "@/platform/context-menu";
import { changeRowHandle, findHandleField } from "@/platform/handle/testutil";
import { findLastButton, findLastEnabledButton } from "@/platform/modals/testutil";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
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
  CaptureStatuses,
  type CaptureStatusesProps,
  commitTextEdit,
  createTestClientWithGrants,
  resolveFocusedTab,
  resolvePendingOpen,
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

/**
 * Renders a tree with an entry for the calculation that writes the channel, named after
 * the channel, and with a new project open.
 */
const renderCalculationTree = async (output: channel.Channel) =>
  await renderLiveTree({
    client,
    root: HOST_ID,
    items: {
      ...Channel.TREE_ITEMS,
      ...createHostItems((c) => [
        Tree.createSource(c.channels, query.keysRequest([output.key]), ({ payload }) =>
          createResource(
            { type: "calculation", key: payload.calculation ?? "" },
            payload.name,
          ),
        ),
      ]),
    },
  });

const renderChannelTree = async (
  host: ReturnType<typeof hostChannels>,
  onStatuses: CaptureStatusesProps["onStatuses"] = () => {},
) =>
  await renderLiveTree({
    client,
    root: HOST_ID,
    items: { ...Channel.TREE_ITEMS, ...host },
    extra: createElement(CaptureStatuses, { onStatuses }),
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
    it("opens the page of the channel when no plot or log is focused", async () => {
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
      expect(tab.resource).toEqual(channel.resourceID(ch.key));
    });

    it("opens the page of the channel that a calculation writes", async () => {
      const ch = await createTestCalculatedChannel(client);
      const { store } = await renderCalculationTree(ch);
      fireEvent.doubleClick(await findTreeRow(ch.name));
      const tab = await resolveFocusedTab(store, client);
      expect(tab).toMatchObject({
        variant: "resource",
        resource: channel.resourceID(ch.key),
      });
    });

    it("waits for the project of the channel that a calculation writes to open", async () => {
      const other = await client.projects.create({ name: uniqueName("other") });
      const { output } = await client.calculations.create({
        name: uniqueName("calc"),
        expression: "return 1",
        project: other.key,
      });
      const ch = await client.channels.retrieve(output);
      const { store } = await renderCalculationTree(ch);
      fireEvent.doubleClick(await findTreeRow(ch.name));
      expect(await resolvePendingOpen(store)).toEqual({
        project: other.key,
        resource: channel.resourceID(output),
      });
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
      expect(within(row).queryByText("Timestamp")).toBeNull();
    });

    it("renames a channel from the context menu", async () => {
      const ch = await createChannel();
      await renderChannelTree(hostChannels(ch));
      const renamed = await renameRow(ch.name);
      await waitFor(async () => {
        const stored = await client.channels.retrieve(ch.key);
        expect(stored.name).toBe(renamed);
        expect(stored.handle).toBe(renamed.toLowerCase());
      });
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    });

    it("asks before a rename moves the handle that a program names", async () => {
      const ch = await createVirtualChannel(client);
      const program = await createProgram(client, ch.handle);
      const handleStatuses = vi.fn<CaptureStatusesProps["onStatuses"]>();
      await renderChannelTree(hostChannels(ch), handleStatuses);
      const renamed = await renameRow(ch.name);
      const dialog = await screen.findByRole("dialog", {
        name: `Rename channel ${ch.name} to ${renamed}`,
      });
      const handle = renamed.toLowerCase();
      await within(dialog).findByText(new RegExp(`The handle becomes ${handle}\\.`));
      const edits = await screen.findByRole("region", {
        name: "Text edited to the new handle",
      });
      await within(edits).findByText(program.name);
      fireEvent.click(await findLastEnabledButton("Rename"));
      await waitFor(async () => {
        const stored = await client.channels.retrieve(ch.key);
        expect(stored).toMatchObject({ name: renamed, handle });
        expect(await readProgram(client, program)).toBe(programText(handle));
      });
      // The status comes only after the dialog closes.
      await waitFor(() =>
        expect(screen.queryByRole("dialog", { hidden: true })).toBeNull(),
      );
      expect(handleStatuses.mock.lastCall?.[0] ?? []).toEqual([]);
    });

    it("shows the old name again when the user cancels the rename", async () => {
      const ch = await createVirtualChannel(client);
      const program = await createProgram(client, ch.handle);
      await renderChannelTree(hostChannels(ch));
      const renamed = await renameRow(ch.name);
      await screen.findByRole("region", { name: "Text edited to the new handle" });
      fireEvent.click(findLastButton("Cancel"));
      expect(await findTreeRow(ch.name)).toBeTruthy();
      expect(screen.queryByText(renamed)).toBeNull();
      const { name, handle } = ch;
      expect(await client.channels.retrieve(ch.key)).toMatchObject({ name, handle });
      expect(await readProgram(client, program)).toBe(programText(handle));
    });

    it("keeps a handle that a person set across a rename, with no dialog", async () => {
      const ch = await createChannel({ handle: uniqueName("set"), virtual: true });
      const program = await createProgram(client, ch.handle);
      await renderChannelTree(hostChannels(ch));
      const renamed = await renameRow(ch.name);
      await waitFor(async () =>
        expect(await client.channels.retrieve(ch.key)).toMatchObject({
          name: renamed,
          handle: ch.handle,
        }),
      );
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(await readProgram(client, program)).toBe(programText(ch.handle));
    });

    it("says that the handle moved when no dialog showed it", async () => {
      const ch = await createChannel({ name: "", handle: uniqueName("pt") });
      const handleStatuses = vi.fn<CaptureStatusesProps["onStatuses"]>();
      await renderChannelTree(hostChannels(ch), handleStatuses);
      const renamed = await renameRow(ch.handle);
      const handle = renamed.toLowerCase();
      await waitFor(() =>
        expect(handleStatuses).toHaveBeenLastCalledWith([
          expect.objectContaining({
            variant: "info",
            name: renamed,
            message: `The handle is now ${handle}`,
            description: expect.stringContaining(
              `Files and scripts that use ${ch.handle} stop working.`,
            ),
          }),
        ]),
      );
      expect((await client.channels.retrieve(ch.key)).handle).toBe(handle);
    });

    it("says nothing of the handle when a rename keeps it", async () => {
      const ch = await createVirtualChannel(client);
      const handleStatuses = vi.fn<CaptureStatusesProps["onStatuses"]>();
      await renderChannelTree(hostChannels(ch), handleStatuses);
      const renamed = await renameRow(ch.name, ch.name.toUpperCase());
      await waitFor(async () =>
        expect(await client.channels.retrieve(ch.key)).toMatchObject({
          name: renamed,
          handle: ch.handle,
        }),
      );
      // The status comes only after the dialog closes.
      await waitFor(() =>
        expect(screen.queryByRole("dialog", { hidden: true })).toBeNull(),
      );
      expect(handleStatuses.mock.lastCall?.[0] ?? []).toEqual([]);
    });

    it("says that the handle stays when another channel has the new one", async () => {
      const other = await createVirtualChannel(client);
      const ch = await createVirtualChannel(client);
      const program = await createProgram(client, ch.handle);
      const handleStatuses = vi.fn<CaptureStatusesProps["onStatuses"]>();
      await renderChannelTree(hostChannels(ch), handleStatuses);
      await renameRow(ch.name, other.name);
      await waitFor(async () => {
        const stored = await client.channels.retrieve(ch.key);
        expect(stored.name).toBe(other.name);
        expect(stored.handle).toBe(ch.handle);
      });
      await waitFor(() =>
        expect(handleStatuses).toHaveBeenLastCalledWith([
          expect.objectContaining({
            name: other.name,
            message: `The handle stays ${ch.handle}`,
            description: `"${other.name}" has the handle ${other.handle}.`,
          }),
        ]),
      );
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(await readProgram(client, program)).toBe(programText(ch.handle));
    });

    it("says why in the prompt when another channel holds the new handle", async () => {
      const taken = await createVirtualChannel(client);
      const ch = await createVirtualChannel(client);
      await renderChannelTree(hostChannels(ch));
      await changeRowHandle(ch.name, taken.handle);
      await screen.findByText(
        new RegExp(`^A channel with the handle ${taken.handle} already exists`),
      );
      expect((await findHandleField()).value).toBe(taken.handle);
      expect((await client.channels.retrieve(ch.key)).handle).toBe(ch.handle);
    });

    it("asks before a new handle edits a program that names the channel", async () => {
      const ch = await createVirtualChannel(client);
      const program = await createProgram(client, ch.handle);
      await renderChannelTree(hostChannels(ch));
      const handle = uniqueName("changed");
      await changeRowHandle(ch.name, handle);
      await screen.findByRole("dialog", {
        name: `Change handle of channel ${ch.handle} to ${handle}`,
      });
      const edited = await screen.findByRole("region", {
        name: "Text edited to the new handle",
      });
      await within(edited).findByText(program.name);
      fireEvent.click(await findLastEnabledButton("Change"));
      await waitFor(async () => {
        const stored = await client.channels.retrieve(ch.key);
        expect(stored.handle).toBe(handle);
        expect(stored.name).toBe(ch.name);
        expect(await readProgram(client, program)).toBe(programText(handle));
      });
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    });

    it("notes a new handle from another viewer while the dialog asks", async () => {
      const ch = await createVirtualChannel(client);
      const program = await createProgram(client, ch.handle);
      await renderChannelTree(hostChannels(ch));
      const handle = uniqueName("changed");
      await changeRowHandle(ch.name, handle);
      await screen.findByRole("region", { name: "Text edited to the new handle" });
      await findLastEnabledButton("Change");
      const other = uniqueName("other");
      const change = impact.editChannel(ch.key, { handle: other });
      const { token } = await client.impact.plan(change);
      await client.impact.apply(change, { token });
      fireEvent.click(findLastButton("Change"));
      await screen.findByText("These records changed. Check them again.");
      expect((await client.channels.retrieve(ch.key)).handle).toBe(other);
      await screen.findByRole("dialog", {
        name: `Change handle of channel ${other} to ${handle}`,
      });
      fireEvent.click(await findLastEnabledButton("Change"));
      await waitFor(async () => {
        expect((await client.channels.retrieve(ch.key)).handle).toBe(handle);
        expect(await readProgram(client, program)).toBe(programText(handle));
      });
    });

    it("keeps the handle when the user cancels the change", async () => {
      const ch = await createVirtualChannel(client);
      const program = await createProgram(client, ch.handle);
      await renderChannelTree(hostChannels(ch));
      const handle = uniqueName("changed");
      await changeRowHandle(ch.name, handle);
      await screen.findByRole("region", { name: "Text edited to the new handle" });
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() => expect(screen.getAllByRole("dialog")).toHaveLength(1));
      expect((await findHandleField()).value).toBe(handle);
      expect((await client.channels.retrieve(ch.key)).handle).toBe(ch.handle);
      expect(await readProgram(client, program)).toBe(programText(ch.handle));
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
