// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type arc,
  channel as channelClient,
  DataType,
  impact,
  lineplot,
  type resource,
  task as taskClient,
} from "@synnaxlabs/client";
import {
  createEmptyRole,
  createTestClient,
  createTestClientAs,
  createTestClientWithPolicy,
  createTestUser,
  newIndexedPair,
  RoleClients,
} from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { Access as PAccess } from "@synnaxlabs/pluto";
import { binary, uuid } from "@synnaxlabs/x";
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
import { describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Channel } from "@/feature/channel";
import {
  createPlot,
  createReadTask,
  createVirtualChannel,
  expectGone,
  findChoiceOf,
  hostChannels,
  openDelete,
  pickChoice,
  waitForDelete,
} from "@/feature/channel/testutil";
import { ProbeMosaic } from "@/feature/panel/testutil";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { ContextMenu } from "@/platform/context-menu";
import { findLastButton, findSurface, isModalDrawn } from "@/platform/modals/testutil";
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

const createChannel = async (overrides: Partial<channelClient.New> = {}) =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.TIMESTAMP,
    isIndex: true,
    ...overrides,
  });

/** Creates a LabJack T7 whose reads use index, so it blocks a delete of index. */
const createLabJack = async (index: channelClient.Channel) => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  return await client.labjack.devices.create({
    rack: rack.key,
    name: uniqueName("t7"),
    serial: Math.floor(Math.random() * 0xfffffffe) + 1,
    connection: "LJM_ctUSB",
    model: "t7",
    ports: { model: "t7" },
    readIndex: index.key,
  });
};

/** Waits for the dialog's Delete button to finish planning, then clicks it. */
const clickDelete = async () => {
  await waitForDelete();
  fireEvent.click(findLastButton("Delete"));
};

// Clients cannot create built-in channels, so this reads one the Core made.
const retrieveBuiltinChannel = async (): Promise<channelClient.Channel> => {
  const [ch] = await client.channels.retrieve({ builtin: true, limit: 1 });
  assertDefined(ch);
  return ch;
};

/**
 * Creates a user whose role may retrieve and delete ch and others, and returns its
 * client. A spec deletes the retrieve policy to make the next plan fail, and grants it
 * again to retry.
 */
const createChannelUser = async (
  ch: channelClient.Channel,
  ...others: resource.ID[]
) => {
  const role = await createEmptyRole(client);
  const grant = async (action: "retrieve" | "delete") =>
    await client.access.policies.create({
      name: uniqueName("impact"),
      role: role.key,
      objects: [channelClient.resourceID(ch.key), ...others],
      actions: [action],
    });
  await grant("delete");
  const retrieve = await grant("retrieve");
  const { username, password } = await createTestUser(client, { role: role.key });
  return {
    userClient: createTestClientAs(username, password),
    retrieve,
    grantRetrieve: async () => await grant("retrieve"),
  };
};

const programText = (path: string): string => `func a() f64 {\n    return ${path}\n}`;

/** Creates a program whose text names the channel at path. */
const createProgram = async (path: string): Promise<arc.Arc> =>
  await client.arcs.create({
    name: uniqueName("program"),
    type: "automation",
    source: { mode: "text", text: { raw: programText(path) } },
  });

const textOf = async (program: arc.Arc): Promise<string> => {
  const { source } = await client.arcs.retrieve(program.key);
  if (source.mode !== "text") throw new Error("expected a program written as text");
  return source.text.raw;
};

/** Renames the tree row named from in the tree, and returns the new name. */
const renameRow = async (from: string): Promise<string> => {
  await openTreeRowContextMenu(from);
  fireEvent.click(await screen.findByText("Rename"));
  const renamed = uniqueName("renamed");
  commitTextEdit(await awaitTextEditingElement(), renamed);
  return renamed;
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
    it("hauls a regular channel as a channel item", async () => {
      const ch = await createChannel();
      const items = Item.haulItems(
        createResource(channelClient.resourceID(ch.key), ch.name),
        client,
      );
      expect(items).toHaveLength(1);
      expect(items[0].type).toBe("channel");
      expect(items[0].key).toBe(ch.key);
    });

    it("hauls a built-in channel as a channel item", async () => {
      const ch = await retrieveBuiltinChannel();
      const items = Item.haulItems(
        createResource(channelClient.resourceID(ch.key), ch.name),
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
      PAccess.useCreateGranted(lineplot.TYPE_RESOURCE_ID)
        ? createElement("span", null, PLOT_GRANTED)
        : null;
    const layoutWithGrant = createElement(
      Fragment,
      null,
      createElement(GrantProbe),
      createElement(ProbeMosaic, { types: ["lineplot"] }),
    );

    it("should open a plot of a channel dropped on the layout", async () => {
      const ch = await createChannel({
        dataType: DataType.FLOAT32,
        isIndex: false,
        virtual: true,
      });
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
      const plot = await client.lineplots.retrieve(tab.resource.key);
      expect(plot.channels.y1).toEqual([ch.key]);
    });

    it("should open no plot of a channel a plot cannot draw", async () => {
      const ch = await createChannel({
        dataType: DataType.STRING,
        isIndex: false,
        virtual: true,
      });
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
    const factsOf = (ch: { key: channelClient.Key; name: string }): string | null => {
      const resource = createResource(channelClient.resourceID(ch.key), ch.name);
      const preview = Item.haulPreview({
        resource,
        client,
        count: 1,
        resolveColor: () => undefined,
      });
      const { container } = render(preview);
      return container.querySelector(".lyra-haul-preview__facts")?.textContent ?? null;
    };

    it("previews a channel with its data type and index", async () => {
      const index = await createChannel();
      const ch = await createChannel({
        dataType: DataType.FLOAT64,
        isIndex: false,
        index: index.key,
      });
      expect(factsOf(ch)).toBe(`float64·${index.name}`);
    });

    it("previews a channel missing from the cache by its type name", () => {
      expect(factsOf({ key: 2 ** 20, name: "uncached" })).toBe("Channel");
    });
  });

  describe("onSelect", () => {
    it("creates a line plot for the selection when no plot is focused", async () => {
      const [, ch] = await newIndexedPair(client);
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
      const plot = await client.lineplots.retrieve(tab.resource.key);
      expect(plot.name).toBe("Line plot");
      expect(plot.channels.y1).toContain(ch.key);
    });

    it("adds the selection to the focused line plot", async () => {
      const [, ch] = await newIndexedPair(client);
      const proj = await client.projects.create({
        name: uniqueName("proj"),
      });
      const plot = await client.lineplots.create({
        project: proj.key,
        name: uniqueName("plot"),
      });
      const host = hostChannels(ch);
      const { store } = await renderChannelTree(host);
      const tabKey = uuid.create();
      const pan = await client.panels.create({
        name: uniqueName("panel"),
        project: proj.key,
        root: {
          variant: "leaf",
          tabs: [
            {
              variant: "resource",
              key: tabKey,
              resource: lineplot.resourceID(plot.key),
            },
          ],
        },
      });
      store.dispatch(Session.Project.select(proj.key));
      store.dispatch(Session.Panel.select({ key: pan.key }));
      store.dispatch(
        Session.Panel.internalSelectTab({
          key: pan.key,
          tabKey,
          otherTabKeys: [tabKey],
        }),
      );
      fireEvent.doubleClick(await findTreeRow(ch.name));
      await waitFor(async () => {
        const { channels } = await client.lineplots.retrieve(plot.key);
        expect(channels.y1).toContain(ch.key);
      });
    });

    it("opens a virtual channel without an expression in a log", async () => {
      const virtualCh = await createChannel({ isIndex: false, virtual: true });
      const proj = await client.projects.create({
        name: uniqueName("proj"),
      });
      const host = hostChannels(virtualCh);
      const { store } = await renderChannelTree(host);
      store.dispatch(Session.Project.select(proj.key));
      fireEvent.doubleClick(await findTreeRow(virtualCh.name));
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource.type).toBe("log");
      const opened = await client.logs.retrieve(tab.resource.key);
      expect(opened.name).toBe("Log");
      expect(opened.channels.map((e) => e.channel)).toContain(virtualCh.key);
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
      const ch = await createChannel();
      await renderChannelTree(hostChannels(ch));
      const row = await screen.findByRole("treeitem", { name: new RegExp(ch.name) });
      expect(within(row).getByText(ch.name)).toBeVisible();
      expect(within(row).getByText("Timestamp")).not.toBeVisible();
    });

    it("renames a channel from the context menu", async () => {
      const ch = await createChannel();
      const host = hostChannels(ch);
      await renderChannelTree(host);
      await openTreeRowContextMenu(ch.name);
      fireEvent.click(await screen.findByText("Rename"));
      const editor = await awaitTextEditingElement();
      const renamed = uniqueName("renamed");
      commitTextEdit(editor, renamed);
      await waitFor(async () =>
        expect((await client.channels.retrieve(ch.key)).name).toBe(renamed),
      );
    });

    it("asks before a rename edits a program that names the channel", async () => {
      const ch = await createVirtualChannel(client);
      const program = await createProgram(ch.name);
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
        expect(await textOf(program)).toBe(programText(renamed));
      });
    });

    it("notes a rename by another viewer while the dialog asks", async () => {
      const ch = await createVirtualChannel(client);
      const program = await createProgram(ch.name);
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
        expect(await textOf(program)).toBe(programText(renamed));
      });
    });

    it("shows the old name again when the user cancels the rename", async () => {
      const ch = await createVirtualChannel(client);
      const program = await createProgram(ch.name);
      await renderChannelTree(hostChannels(ch));
      const renamed = await renameRow(ch.name);
      await screen.findByRole("region", { name: "Text edited to the new name" });
      expect(await findTreeRow(renamed)).toBeTruthy();
      fireEvent.click(findLastButton("Cancel"));
      expect(await findTreeRow(ch.name)).toBeTruthy();
      expect(screen.queryByText(renamed)).toBeNull();
      expect((await client.channels.retrieve(ch.key)).name).toBe(ch.name);
      expect(await textOf(program)).toBe(programText(ch.name));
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
      await clickDelete();
      await expectGone(async () => await client.channels.retrieve(ch.key));
    });

    it("wraps a long channel name inside the dialog", async () => {
      const ch = await client.channels.create({
        name: `${uniqueName("ch")}_${"pressure_".repeat(12)}`,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const task = await createReadTask(client, [ch.key]);
      // A task delete also needs update on the task's rack, which the user lacks.
      const userClient = await createTestClientWithPolicy(client, {
        name: uniqueName("impact"),
        objects: [channelClient.resourceID(ch.key), taskClient.resourceID(task.key)],
        actions: ["retrieve", "delete"],
      });
      await openDelete(userClient, [ch]);
      const surface = findSurface();
      const insideSurface = (el: HTMLElement): boolean => {
        const text = document.createRange();
        text.selectNodeContents(el);
        return (
          text.getBoundingClientRect().right <= surface.getBoundingClientRect().right
        );
      };
      expect(insideSurface(await screen.findByText(`Delete channel ${ch.name}`))).toBe(
        true,
      );
      await pickChoice(task.name, "Delete task");
      await clickDelete();
      const denied = await screen.findByText(`Cannot delete channel ${ch.name}`);
      expect(insideSurface(denied)).toBe(true);
    });

    it("deletes a task that blocks the delete once the user picks it", async () => {
      const ch = await createChannel();
      const task = await createReadTask(client, [ch.key]);
      await renderChannelTree(hostChannels(ch));
      await openTreeRowContextMenu(ch.name);
      fireEvent.click(await screen.findByText("Delete"));
      await screen.findByRole("region", { name: "Blocks the delete" });
      await screen.findByText(task.name);
      await clickDelete();
      await screen.findByText("Uses the channel");
      await screen.findByText("1 record blocks the delete");
      screen.getByText('Select "Remove from task" or "Delete task", or cancel.');
      expect((await client.channels.retrieve(ch.key)).key).toBe(ch.key);
      await pickChoice(task.name, "Delete task");
      await waitFor(() => expect(screen.queryByText("Uses the channel")).toBeNull());
      await clickDelete();
      await expectGone(async () => await client.channels.retrieve(ch.key));
      await expectGone(async () => await client.tasks.retrieve({ key: task.key }));
    });

    it("keeps the dialog unseen until its first plan arrives", async () => {
      const ch = await createChannel();
      await createReadTask(client, [ch.key]);
      await renderChannelTree(hostChannels(ch));
      await openTreeRowContextMenu(ch.name);
      fireEvent.click(await screen.findByText("Delete"));
      expect(isModalDrawn()).toBe(false);
      await screen.findByRole("region", { name: "Blocks the delete" });
      expect(isModalDrawn()).toBe(true);
      expect(screen.getByRole("dialog").contains(document.activeElement)).toBe(true);
    });

    it("shows the spinner when the plan is slow, then the records", async () => {
      const ch = await createChannel();
      await createReadTask(client, [ch.key]);
      await renderChannelTree(hostChannels(ch));
      await openTreeRowContextMenu(ch.name);
      const item = await screen.findByText("Delete");
      // Everything under fake timers runs at once, so the plan is still in flight when
      // the spinner delay ends.
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        fireEvent.click(item);
        expect(isModalDrawn()).toBe(false);
        act(() => {
          vi.advanceTimersByTime(1000);
        });
      } finally {
        vi.useRealTimers();
      }
      screen.getByText("Listing the records that this delete touches");
      await waitFor(() => expect(isModalDrawn()).toBe(true));
      await screen.findByRole("region", { name: "Blocks the delete" });
      expect(
        screen.queryByText("Listing the records that this delete touches"),
      ).toBeNull();
    });

    it("deletes every task that blocks the delete with one check", async () => {
      const ch = await createChannel();
      const first = await createReadTask(client, [ch.key]);
      const second = await createReadTask(client, [ch.key]);
      await renderChannelTree(hostChannels(ch));
      await openTreeRowContextMenu(ch.name);
      fireEvent.click(await screen.findByText("Delete"));
      await screen.findByText(first.name);
      await screen.findByText(second.name);
      fireEvent.click(await screen.findByRole("checkbox", { name: "Delete all too" }));
      for (const t of [first, second])
        expect(await findChoiceOf(t.name)).toHaveAccessibleName(
          `${t.name} Delete task`,
        );
      await clickDelete();
      await expectGone(async () => await client.channels.retrieve(ch.key));
      await expectGone(async () => await client.tasks.retrieve({ key: first.key }));
      await expectGone(async () => await client.tasks.retrieve({ key: second.key }));
    });

    it("shows the new plan when a holder appears before the delete", async () => {
      const ch = await createChannel({
        dataType: DataType.FLOAT32,
        isIndex: false,
        virtual: true,
      });
      await renderChannelTree(hostChannels(ch));
      await openTreeRowContextMenu(ch.name);
      fireEvent.click(await screen.findByText("Delete"));
      await screen.findByText(
        "Deletes the channel and its data. Nothing else uses it. " +
          "This action cannot be undone.",
      );
      const proj = await client.projects.create({ name: uniqueName("proj") });
      const plot = await client.lineplots.create({
        project: proj.key,
        name: uniqueName("plot"),
        channels: { y1: [ch.key] },
      });
      await clickDelete();
      await screen.findByText("These records changed. Check them again.");
      await screen.findByText("Loses the channel");
      await screen.findByText(plot.name);
      expect((await client.channels.retrieve(ch.key)).key).toBe(ch.key);
    });

    it("offers no Delete too for a blocker that the delete cannot remove", async () => {
      const index = await createChannel();
      const device = await createLabJack(index);
      await openDelete(client, [index]);
      const blocks = await screen.findByRole("region", { name: "Blocks the delete" });
      await within(blocks).findByText(device.name);
      expect(within(blocks).queryByRole("checkbox")).toBeNull();
      await clickDelete();
      await screen.findByText("1 record blocks the delete");
      screen.getByText("Remove the channel from it, or cancel.");
      expect((await client.channels.retrieve(index.key)).key).toBe(index.key);
    });

    it("says what to do when only some blockers offer Delete too", async () => {
      const index = await createChannel();
      await createLabJack(index);
      const data = await createChannel({
        dataType: DataType.FLOAT32,
        isIndex: false,
        index: index.key,
      });
      await openDelete(client, [index]);
      await screen.findByRole("checkbox", { name: `${data.name} Delete too` });
      await clickDelete();
      await screen.findByText("2 records block the delete");
      screen.getByText(
        'Check "Delete too" where it shows, remove the channel from the rest, or ' +
          "cancel.",
      );
      expect((await client.channels.retrieve(index.key)).key).toBe(index.key);
    });

    // The device uses only the index, which the user opened the delete on.
    it("names one channel to remove after Delete too picks a second", async () => {
      const index = await createChannel();
      await createLabJack(index);
      const data = await createChannel({
        dataType: DataType.FLOAT32,
        isIndex: false,
        index: index.key,
      });
      await openDelete(client, [index]);
      fireEvent.click(
        await screen.findByRole("checkbox", { name: `${data.name} Delete too` }),
      );
      await clickDelete();
      await screen.findByText("1 record blocks the delete");
      screen.getByText("Remove the channel from it, or cancel.");
    });

    it("focuses the pick of the first blocker when the records arrive", async () => {
      const ch = await createChannel();
      const task = await createReadTask(client, [ch.key]);
      await openDelete(client, [ch]);
      const choice = await findChoiceOf(task.name);
      await waitFor(() => expect(document.activeElement).toBe(choice));
    });

    it("keeps the focus off Delete when nothing blocks the delete", async () => {
      const ch = await createVirtualChannel(client);
      await createPlot(client, ch.key);
      await openDelete(client, [ch]);
      await waitForDelete();
      const del = findLastButton("Delete");
      const dialog = del.closest("dialog");
      assertDefined(dialog);
      await waitFor(() => expect(dialog.contains(document.activeElement)).toBe(true));
      await act(async () => {});
      expect(document.activeElement).not.toBe(del);
    });

    it("passes the scroll of a long list on to the dialog at its end", async () => {
      const ch = await createVirtualChannel(client);
      const proj = await client.projects.create({ name: uniqueName("proj") });
      await client.lineplots.create(
        Array.from({ length: 9 }, () => ({
          project: proj.key,
          name: uniqueName("plot"),
          channels: { y1: [ch.key] },
        })),
      );
      await openDelete(client, [ch]);
      const list = await screen.findByRole("region", {
        name: "Loses the channel, 9 records",
      });
      expect(getComputedStyle(list).overscrollBehaviorY).toBe("auto");
      const scrolls = (el: HTMLElement) =>
        ["auto", "scroll"].includes(getComputedStyle(el).overflowY);
      let body = list.parentElement;
      while (body != null && !scrolls(body)) body = body.parentElement;
      assertDefined(body);
      expect(getComputedStyle(body).overscrollBehaviorY).toBe("contain");
    });

    it("plans again when the user presses Try again", async () => {
      const ch = await createChannel();
      const { userClient, retrieve, grantRetrieve } = await createChannelUser(ch);
      assertDefined(Item.ContextMenu);
      await renderTreeContextMenu(Item.ContextMenu, {
        client: userClient,
        resources: [createResource(channelClient.resourceID(ch.key), ch.name)],
      });
      const item = await screen.findByText("Delete");
      // The plan needs retrieve on the channel, so losing it fails the plan.
      await client.access.policies.delete(retrieve.key);
      fireEvent.click(item);
      const failed = "Failed to list the records that this delete touches";
      await screen.findByText(failed);
      // The user can press Try again only once the dialog draws.
      await waitFor(() => expect(isModalDrawn()).toBe(true));
      expect(findLastButton("Delete")).toHaveAttribute("aria-disabled", "true");
      await grantRetrieve();
      const retry = findLastButton("Try again");
      retry.focus();
      fireEvent.click(retry);
      expect(screen.getByRole("dialog")).toHaveFocus();
      await screen.findByText(
        "Deletes the channel and its data. Nothing else uses it. " +
          "This action cannot be undone.",
      );
      expect(screen.queryByText(failed)).toBeNull();
      await clickDelete();
      await expectGone(async () => await client.channels.retrieve(ch.key));
    });

    it("keeps the records listed when a plan after a pick fails", async () => {
      const ch = await createChannel();
      const data = await createChannel({
        isIndex: false,
        index: ch.key,
        dataType: DataType.FLOAT32,
      });
      const { userClient, retrieve, grantRetrieve } = await createChannelUser(
        ch,
        channelClient.resourceID(data.key),
      );
      assertDefined(Item.ContextMenu);
      await renderTreeContextMenu(Item.ContextMenu, {
        client: userClient,
        resources: [createResource(channelClient.resourceID(ch.key), ch.name)],
      });
      fireEvent.click(await screen.findByText("Delete"));
      const pick = await screen.findByRole("checkbox", {
        name: `${data.name} Delete too`,
      });
      // The plan needs retrieve on the channel, so losing it fails the next plan.
      await client.access.policies.delete(retrieve.key);
      pick.focus();
      fireEvent.click(pick);
      const failed = "Failed to update the records";
      await screen.findByText(failed);
      expect(pick).toHaveFocus();
      expect(findLastButton("Delete")).toHaveAttribute("aria-disabled", "true");
      await grantRetrieve();
      fireEvent.click(findLastButton("Try again"));
      await waitFor(() => expect(screen.queryByText(failed)).toBeNull());
      await waitFor(() =>
        expect(findLastButton("Delete").getAttribute("aria-disabled")).toBeNull(),
      );
      expect(pick).toBeChecked();
    });

    it("keeps the records listed while the names of new records load", async () => {
      const index = await createChannel();
      const data = await createChannel({
        isIndex: false,
        index: index.key,
        dataType: DataType.FLOAT32,
      });
      const task = await createReadTask(client, [data.key]);
      await openDelete(client, [index]);
      const pick = await screen.findByRole("checkbox", {
        name: `${data.name} Delete too`,
      });
      // Until the task that the pick brings shows, each change keeps the channel in
      // view and Delete locked.
      const early = new Set<string>();
      const observer = new MutationObserver(() => {
        if (screen.queryByText(task.name) != null) return;
        if (!screen.queryAllByText(data.name).some((el) => el.checkVisibility()))
          early.add("records hidden");
        if (findLastButton("Delete").getAttribute("aria-disabled") !== "true")
          early.add("Delete open");
      });
      observer.observe(document.body, {
        subtree: true,
        childList: true,
        attributes: true,
        characterData: true,
      });
      fireEvent.click(pick);
      await screen.findByText(task.name);
      observer.disconnect();
      expect([...early]).toEqual([]);
    });

    it("plans again on Delete after a listed record is deleted elsewhere", async () => {
      const ch = await createVirtualChannel(client);
      const kept = await createPlot(client, ch.key);
      const gone = await createPlot(client, ch.key);
      await openDelete(client, [ch]);
      await screen.findByText(gone.name);
      await client.lineplots.delete(gone.key);
      // The client's cache drops the record, and the dialog keeps the plan's name.
      await expectGone(() => client.resources.retrieve(lineplot.resourceID(gone.key)));
      expect(screen.getByText(gone.name)).toBeVisible();
      expect(screen.queryByText(gone.key)).toBeNull();
      await clickDelete();
      await screen.findByText("These records changed. Check them again.");
      await waitFor(() => expect(screen.queryByText(gone.name)).toBeNull());
      expect(screen.queryByText(gone.key)).toBeNull();
      expect(screen.getByText(kept.name)).toBeVisible();
      expect((await client.channels.retrieve(ch.key)).key).toBe(ch.key);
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
        retrieve: [channelClient.TYPE_RESOURCE_ID],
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
      const source = await createVirtualChannel(client);
      const calc = await client.calculations.create({
        name: uniqueName("calc"),
        expression: `return ${source.name} * 2`,
      });
      // The Core writes an error status to the calculation once its input is gone.
      await client.channels.delete(source.key);
      const description = await waitFor(async () => {
        const { status } = await client.calculations.retrieve({
          key: calc.key,
          includeStatus: true,
        });
        expect(status?.variant).toEqual("error");
        expect(status?.description).toBeTruthy();
        return status?.description ?? "";
      });
      const output = await client.channels.retrieve(calc.output);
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
        resources: [createResource(channelClient.resourceID(ch.key), ch.name)],
      });
      expect(await screen.findByText("Reload Console")).toBeTruthy();
    });

    it("withholds rename from a built-in channel", async () => {
      const ch = await retrieveBuiltinChannel();
      assertDefined(Item.ContextMenu);
      await renderTreeContextMenu(Item.ContextMenu, {
        client,
        resources: [createResource(channelClient.resourceID(ch.key), ch.name)],
      });
      // Delete shares the update permission the rename item needs, so its presence
      // proves the gate resolved before the absence below is read.
      expect(await screen.findByText("Delete")).toBeTruthy();
      expect(screen.queryByText("Rename")).toBeNull();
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
      resources: [createResource(channelClient.resourceID(ch.key), ch.name)],
    });
    fireEvent.click(await screen.findByText("Copy as JSON"));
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
      resources: [createResource(channelClient.resourceID(ch.key), ch.name)],
    });
    expect(await screen.findByText("Copy as JSON")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
    expect(screen.queryByText("Group selection")).toBeNull();
    expect(screen.queryByText("Delete")).toBeNull();
  });
});
