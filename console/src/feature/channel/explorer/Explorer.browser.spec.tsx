// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  connection,
  DataType,
  type group,
  panel,
  type rack,
  type Synnax as Client,
  type task,
  TimeSpan,
  TimeStamp,
  view,
} from "@synnaxlabs/client";
import {
  createChannelGroup,
  createTestClient,
  failRequests,
  holdRequests,
  newStoredChannel,
} from "@synnaxlabs/client/testutil";
import { Unreachable } from "@synnaxlabs/freighter";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Synnax } from "@synnaxlabs/pluto";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { Channel } from "@/feature/channel";
import {
  createFailedCalculation,
  createProgram,
  createVirtualChannel,
  programText,
  readProgram,
} from "@/feature/channel/testutil";
import { Group } from "@/feature/group";
import { findDownloadDialog } from "@/platform/framer/testutil";
import { findHandleField } from "@/platform/handle/testutil";
import { Modals } from "@/platform/modals";
import { findButton, findLastButton } from "@/platform/modals/testutil";
import { Task } from "@/platform/task";
import { createRegistry } from "@/platform/task/testutil";
import { Tree } from "@/platform/tree";
import { View } from "@/platform/view";
import { createTabWrapper, createTestView } from "@/platform/view/testutil";
import {
  awaitTextEditingElement,
  captureBrowserDownloads,
  centerOf,
  commitTextEdit,
  createTestClientWithGrants,
  expectNear,
  getBySelector,
  getCaret,
  openSubmenu,
  pickOption,
  renderLazy,
  resolveFocusedTab,
  type TestStore,
  textLeftOf,
  uniqueToken,
} from "@/testutil";

const client = createTestClient();

const { Content: Explorer } = Channel.Explorer.TAB;

const REGISTRY = createRegistry();

const openTask = vi.fn();

const BINDINGS = Object.fromEntries(
  View.COMMANDS.map(({ key, keys = [] }) => [key, keys]),
);

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
};

// The items of the tree that the Console mounts above every tab.
const ITEMS: Tree.Items = {
  ...Channel.TREE_ITEMS,
  ...Group.createTreeItems([Channel.GROUP_MEMBER]),
  task: Tree.createItem({
    typeName: "Task",
    useOnSelect: () => (record: Tree.Resource) => openTask(record.name),
  }),
};

interface RenderOptions {
  /** The width of the pane. */
  width?: number;
  /** The client the Console reads through. */
  viewer?: Client;
}

/**
 * Renders the explorer in a tab that shows the saved view, or all channels, in a pane
 * of the given width.
 */
const renderExplorer = async (
  shown?: view.View,
  { width, viewer = client }: RenderOptions = {},
): Promise<TestStore> => {
  const { wrapper, store } = await createTabWrapper({
    client,
    as: viewer,
    tab:
      shown == null
        ? { variant: "view", type: Channel.Explorer.TAB_TYPE }
        : { variant: "resource", resource: view.resourceID(shown.key) },
    bindings: BINDINGS,
  });
  await renderLazy(
    <Synnax.TestProvider client={viewer} status={CONNECTED}>
      <Haul.Provider>
        <Task.RegistryProvider registry={REGISTRY}>
          <Tree.Provider items={ITEMS}>
            <div style={{ width, height: 600 }}>
              <Explorer />
            </div>
            <Modals.Stack />
          </Tree.Provider>
        </Task.RegistryProvider>
      </Haul.Provider>
    </Synnax.TestProvider>,
    { wrapper },
  );
  await screen.findByPlaceholderText("Search channels...");
  return store;
};

interface Grouped {
  outer: group.Group;
  inner: group.Group;
  /** Made first, so a list in the order of creation puts it first. */
  zulu: channel.Channel;
  alpha: channel.Channel;
}

/** Creates two channels in a group inside another group. */
const createGrouped = async (): Promise<Grouped> => {
  const tok = uniqueToken();
  const outer = await createChannelGroup(client);
  const inner = await createChannelGroup(client, outer);
  const zulu = await client.channels.create({
    name: `zulu_${tok}`,
    dataType: DataType.FLOAT32,
    virtual: true,
    group: inner.key,
  });
  const alpha = await client.channels.create({
    name: `alpha_${tok}`,
    dataType: DataType.UINT8,
    virtual: true,
    group: inner.key,
  });
  return { outer, inner, zulu, alpha };
};

const createView = async (
  grouping: view.ChannelGrouping,
  where?: channel.Where,
): Promise<view.View> =>
  await createTestView(client, {
    name: uniqueName("view"),
    type: "channel",
    where,
    grouping,
  });

/** Creates a view of only the channels. */
const createViewOf = async (
  grouping: view.ChannelGrouping,
  channels: channel.Channel[],
): Promise<view.View> =>
  await createView(grouping, { key: { in: channels.map(({ key }) => key) } });

const createLabJack = async (rackKey: rack.Key) =>
  await client.labjack.devices.create({
    rack: rackKey,
    name: uniqueName("daq"),
    serial: Math.floor(Math.random() * 0xfffffffe) + 1,
    connection: "LJM_ctUSB",
    model: "t7",
  });

type LabJack = Awaited<ReturnType<typeof createLabJack>>;

interface Read {
  device: LabJack;
  tsk: task.Task;
}

/** Creates a LabJack read of its own device that reads each channel at its port. */
const createRead = async (ports: [channel.Channel, string][]): Promise<Read> => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  const device = await createLabJack(rack.key);
  const tsk = await rack.createTask({
    name: uniqueName("read"),
    type: "labjack_read",
    config: {
      device: device.key,
      channels: ports.map(([{ key: ch }, port]) => ({
        type: "analog",
        key: port,
        channel: ch,
        port,
      })),
    },
  });
  return { device, tsk };
};

/** @returns the name of each channel in the list, in order. */
const listed = (): (string | null)[] =>
  within(screen.getByRole("list", { name: "Channels" }))
    .queryAllByRole("listitem")
    .map((item) => item.getAttribute("aria-label"));

/** @returns the button of the heading of a group, which holds its name and count. */
const queryHeading = (name: string, count: number): HTMLElement | undefined =>
  within(screen.getByRole("list", { name: "Channels" }))
    .queryAllByRole("button")
    .find(({ textContent }) => textContent === `${name}${count}`);

const findHeading = async (name: string, count: number): Promise<HTMLElement> => {
  await screen.findByRole("list", { name: "Channels" });
  return await waitFor(() => {
    const heading = queryHeading(name, count);
    assertDefined(heading);
    return heading;
  });
};

const findLine = async ({ name }: channel.Channel): Promise<HTMLElement> =>
  await screen.findByRole("listitem", { name });

const search = (term: string): void => {
  fireEvent.change(screen.getByPlaceholderText("Search channels..."), {
    target: { value: term },
  });
};

/** @returns whether the element a comes before the element b on screen. */
const isAbove = (a: Element, b: Element): boolean =>
  a.getBoundingClientRect().bottom <= b.getBoundingClientRect().top + 1;

const checkboxOf = async (ch: channel.Channel): Promise<HTMLInputElement> =>
  within(await findLine(ch)).getByRole<HTMLInputElement>("checkbox");

/** Picks the order of the list. */
const sortBy = async (name: string): Promise<void> => {
  fireEvent.click(
    await screen.findByRole("button", { name: /\b(Name|Largest first)$/ }),
  );
  fireEvent.click(await screen.findByRole("option", { name }));
};

/** Renames the channel from the menu of its line, and returns the new name. */
const renameLine = async (ch: channel.Channel): Promise<string> => {
  fireEvent.contextMenu(await findLine(ch));
  fireEvent.click(await screen.findByText("Rename"));
  const name = uniqueName("renamed");
  commitTextEdit(await awaitTextEditingElement(), name);
  return name;
};

describe("channel explorer", () => {
  describe("group by folder", () => {
    it("should list the channels by name under the path of their folder", async () => {
      const { outer, inner, zulu, alpha } = await createGrouped();
      const loose = await createVirtualChannel(client);
      await renderExplorer(await createViewOf("folder", [zulu, alpha, loose]));
      const folder = await findHeading(`${outer.handle}.${inner.handle}`, 2);
      const rest = await findHeading("No folder", 1);
      expect(listed()).toEqual([alpha.name, zulu.name, loose.name]);
      const order = [
        folder,
        await findLine(alpha),
        await findLine(zulu),
        rest,
        await findLine(loose),
      ];
      order.slice(1).forEach((item, i) => expect(isAbove(order[i], item)).toBe(true));
    });

    it("should line up a heading with the lines below it", async () => {
      const { outer, inner, zulu, alpha } = await createGrouped();
      await renderExplorer(await createViewOf("folder", [zulu, alpha]));
      const name = `${outer.handle}.${inner.handle}`;
      const heading = await findHeading(name, 2);
      const line = await findLine(alpha);
      expectNear(centerOf(getCaret(heading)), centerOf(await checkboxOf(alpha)));
      expectNear(
        centerOf(getBySelector(heading, "svg")),
        centerOf(getBySelector(line, "svg.lyra-icon")),
      );
      expectNear(
        textLeftOf(within(heading).getByText(name)),
        textLeftOf(within(line).getByText(alpha.name)),
      );
    });

    it("should list the channels of a filter in the name order of the tree", async () => {
      const holder = await createChannelGroup(client);
      const tok = uniqueToken();
      // The Core orders a digit before an underscore, and the locale orders the
      // underscore first.
      const [digit, underscore] = await client.channels.create(
        ["x1", "x_"].map((prefix) => ({
          name: `${prefix}_${tok}`,
          dataType: DataType.FLOAT32,
          virtual: true,
          group: holder.key,
        })),
      );
      await renderExplorer(await createView("folder", { within: [holder.key] }));
      await findLine(digit);
      expect(listed()).toEqual([digit.name, underscore.name]);
    });

    it("should close a group, and show its channels again for a search", async () => {
      const { outer, inner, zulu, alpha } = await createGrouped();
      await renderExplorer(await createView("folder", { within: [inner.key] }));
      const name = `${outer.handle}.${inner.handle}`;
      fireEvent.click(await findHeading(name, 2));
      await waitFor(() => expect(listed()).toEqual([]));
      search(zulu.name);
      await waitFor(() => expect(listed()).toEqual([zulu.name]));
      search("");
      await waitFor(() => expect(listed()).toEqual([]));
      fireEvent.click(await findHeading(name, 2));
      await waitFor(() => expect(listed()).toEqual([alpha.name, zulu.name]));
    });

    it("should keep a group closed for a search with no words", async () => {
      const { outer, inner } = await createGrouped();
      await renderExplorer(await createView("folder", { within: [inner.key] }));
      const name = `${outer.handle}.${inner.handle}`;
      fireEvent.click(await findHeading(name, 2));
      await waitFor(() => expect(listed()).toEqual([]));
      search(" . ");
      fireEvent.contextMenu(await findHeading(name, 2));
      expect(await screen.findByText("Expand all")).toBeTruthy();
      expect(listed()).toEqual([]);
    });

    it("should keep the heading of a group in view while its lines scroll past", async () => {
      const tok = uniqueToken();
      const above = await client.groups.create({
        name: `above_${tok}`,
        scope: "channel",
      });
      const below = await client.groups.create({
        name: `below_${tok}`,
        scope: "channel",
      });
      const created = await client.channels.create(
        [above, below].flatMap(({ key }) =>
          Array.from({ length: 60 }, (_, i) => ({
            name: `${tok}_${String(i).padStart(2, "0")}_${key.slice(0, 4)}`,
            dataType: DataType.FLOAT32,
            virtual: true,
            group: key,
          })),
        ),
      );
      onTestFinished(
        async () => await client.channels.delete(created.map(({ key }) => key)),
      );
      await renderExplorer(
        await createView("folder", { within: [above.key, below.key] }),
      );
      await findHeading(above.handle, 60);
      const list = screen.getByRole("list", { name: "Channels" });
      // Only the lines near the screen are drawn.
      expect(listed().length).toBeLessThan(60);
      const { top } = list.getBoundingClientRect();
      // The heading leaves the list and is drawn again as it sticks, so each try reads
      // the one on screen.
      const topOf = ({ handle }: group.Group): number => {
        const heading = queryHeading(handle, 60);
        assertDefined(heading);
        return heading.getBoundingClientRect().top - top;
      };
      const rest = topOf(above);
      list.scrollTo({ top: 1600 });
      await waitFor(() => expect(Math.abs(topOf(above) - rest)).toBeLessThan(12));
      list.scrollTo({ top: 61 * 40 + 1200 });
      await waitFor(() => expect(Math.abs(topOf(below) - rest)).toBeLessThan(12));
    });

    it("should name the project of a folder only when another has the same name", async () => {
      const name = uniqueName("folder");
      const [left, right] = [
        await client.projects.create({ name: uniqueName("left") }),
        await client.projects.create({ name: uniqueName("right") }),
      ];
      const createFolder = async (key: string) =>
        await client.groups.create({
          name,
          parent: { type: "project", key },
          scope: "channel",
        });
      const create = async (folder: group.Group) =>
        await client.channels.create({
          name: uniqueName("ch"),
          dataType: DataType.FLOAT32,
          virtual: true,
          group: folder.key,
        });
      const a = await create(await createFolder(left.key));
      const b = await create(await createFolder(right.key));
      const { outer, inner, alpha } = await createGrouped();
      await renderExplorer(await createViewOf("folder", [a, b, alpha]));
      await findHeading(`${name.toLowerCase()}${left.name}`, 1);
      await findHeading(`${name.toLowerCase()}${right.name}`, 1);
      await findHeading(`${outer.handle}.${inner.handle}`, 1);
    });

    it("should keep the channels of two projects that have no folder apart", async () => {
      const [left, right] = [
        await client.projects.create({ name: uniqueName("left") }),
        await client.projects.create({ name: uniqueName("right") }),
      ];
      const channels = [
        await createVirtualChannel(client, left.key),
        await createVirtualChannel(client, right.key),
        await createVirtualChannel(client),
      ];
      await renderExplorer(await createViewOf("folder", channels));
      await findHeading(`No folder${left.name}`, 1);
      await findHeading(`No folder${right.name}`, 1);
      await findHeading("No folder", 1);
    });
  });

  describe("heading menu", () => {
    it("should select the channels of a group, then deselect them", async () => {
      const { inner, outer, zulu, alpha } = await createGrouped();
      const other = await createVirtualChannel(client);
      await renderExplorer(await createViewOf("folder", [zulu, alpha, other]));
      const name = `${outer.handle}.${inner.handle}`;
      fireEvent.contextMenu(await findHeading(name, 2));
      fireEvent.click(await screen.findByText("Select 2 channels"));
      await screen.findByText("2 selected");
      expect((await checkboxOf(zulu)).checked).toBe(true);
      expect((await checkboxOf(other)).checked).toBe(false);
      fireEvent.contextMenu(await findHeading(name, 2));
      fireEvent.click(await screen.findByText("Deselect 2 channels"));
      await waitFor(() => expect(screen.queryByText("2 selected")).toBeNull());
    });

    it("should close and open every group", async () => {
      const { inner, outer, zulu, alpha } = await createGrouped();
      const other = await createVirtualChannel(client);
      await renderExplorer(await createViewOf("folder", [zulu, alpha, other]));
      const name = `${outer.handle}.${inner.handle}`;
      fireEvent.contextMenu(await findHeading(name, 2));
      fireEvent.click(await screen.findByText("Collapse all"));
      await waitFor(() => expect(listed()).toEqual([]));
      fireEvent.contextMenu(await findHeading(name, 2));
      fireEvent.click(await screen.findByText("Expand all"));
      await waitFor(() => expect(listed()).toHaveLength(3));
    });

    it("should offer nothing that changes the channels or the device", async () => {
      const ch = await createVirtualChannel(client);
      const { device } = await createRead([[ch, "AIN0"]]);
      await renderExplorer(await createViewOf("device", [ch]));
      fireEvent.contextMenu(await findHeading(device.name, 1));
      await screen.findByText("Select 1 channel");
      for (const item of ["Delete", "Rename", "Move to folder"])
        expect(screen.queryByText(item)).toBeNull();
    });

    describe("Download data", () => {
      interface Stored {
        a: channel.Channel;
        b: channel.Channel;
        /** Has no samples that a file can hold. */
        live: channel.Channel;
        apart: channel.Channel;
        folder: group.Group;
      }

      const createStored = async (): Promise<Stored> => {
        const folder = await createChannelGroup(client);
        const dataType = DataType.FLOAT32;
        const [a, b, live, apart] = await client.channels.create([
          { name: uniqueName("a"), dataType, group: folder.key },
          { name: uniqueName("b"), dataType, group: folder.key },
          { name: uniqueName("live"), dataType, group: folder.key, virtual: true },
          { name: uniqueName("apart"), dataType },
        ]);
        return { a, b, live, apart, folder };
      };

      afterEach(() => {
        vi.restoreAllMocks();
      });

      /** Picks the item of the group, and expects a file of its channels. */
      const expectDownload = async (
        heading: HTMLElement,
        name: string,
        selected: number,
      ): Promise<void> => {
        const downloads = captureBrowserDownloads();
        fireEvent.contextMenu(heading);
        fireEvent.click(await screen.findByText("Download data"));
        await findDownloadDialog();
        await screen.findByText(`${selected} selected`);
        const button = findButton("Download");
        await waitFor(() =>
          expect(button.getAttribute("aria-disabled")).not.toBe("true"),
        );
        fireEvent.click(button);
        await waitFor(() => expect(downloads.anchors).toHaveLength(1));
        expect(downloads.anchors[0].download).toBe(`${name}.csv`);
      };

      it("should download the channels of a folder", async () => {
        const { a, b, live, apart, folder } = await createStored();
        await renderExplorer(await createViewOf("folder", [a, b, live, apart]));
        await expectDownload(await findHeading(folder.handle, 3), folder.handle, 2);
      });

      it("should download the channels of a device", async () => {
        const { a, b, live, apart } = await createStored();
        const { device } = await createRead([
          [a, "AIN0"],
          [b, "AIN1"],
          [live, "AIN2"],
        ]);
        await renderExplorer(await createViewOf("device", [a, b, live, apart]));
        await expectDownload(await findHeading(device.name, 3), device.name, 2);
      });

      it("should download the channels of a task", async () => {
        const { a, b, live, apart } = await createStored();
        const { tsk } = await createRead([
          [a, "AIN0"],
          [b, "AIN1"],
          [live, "AIN2"],
        ]);
        await renderExplorer(await createViewOf("task", [a, b, live, apart]));
        await expectDownload(await findHeading(tsk.name, 3), tsk.name, 2);
      });

      it("should count the channels of a group that has no name of its own", async () => {
        const { a, apart } = await createStored();
        await renderExplorer(await createViewOf("folder", [a, apart]));
        await expectDownload(await findHeading("No folder", 1), "1 channel", 1);
      });

      it("should download only the channels that a search leaves in the group", async () => {
        const { a, b, folder } = await createStored();
        await renderExplorer(await createViewOf("folder", [a, b]));
        await findHeading(folder.handle, 2);
        search(a.name);
        await expectDownload(await findHeading(folder.handle, 1), folder.handle, 1);
      });

      it("should download the channels of a closed group", async () => {
        const { a, b, folder } = await createStored();
        await renderExplorer(await createViewOf("folder", [a, b]));
        fireEvent.click(await findHeading(folder.handle, 2));
        await waitFor(() => expect(listed()).toEqual([]));
        await expectDownload(await findHeading(folder.handle, 2), folder.handle, 2);
      });

      it("should leave the item out when a file can hold none of the channels", async () => {
        const { live, folder } = await createStored();
        await renderExplorer(await createViewOf("folder", [live]));
        fireEvent.contextMenu(await findHeading(folder.handle, 1));
        await screen.findByText("Select 1 channel");
        expect(screen.queryByText("Download data")).toBeNull();
      });
    });
  });

  describe("group by device", () => {
    it("should list the channels of a device in the order of their ports", async () => {
      const [a, b, loose] = [
        await createVirtualChannel(client),
        await createVirtualChannel(client),
        await createVirtualChannel(client),
      ];
      const { device, tsk } = await createRead([
        [a, "AIN10"],
        [b, "AIN2"],
      ]);
      await renderExplorer(await createViewOf("device", [a, b, loose]));
      await findHeading(device.name, 2);
      await findHeading("No known device", 1);
      expect(listed()).toEqual([b.name, a.name, loose.name]);
      const line = within(await findLine(b));
      expect(line.getByText("AIN2")).toBeVisible();
      expect(line.getByText(tsk.name)).toBeVisible();
      expect(line.queryByText(device.name)).toBeNull();
    });

    it("should list a channel under each device that a task reads it from", async () => {
      const ch = await createVirtualChannel(client);
      const [first, second] = [
        await createRead([[ch, "AIN0"]]),
        await createRead([[ch, "AIN7"]]),
      ];
      await renderExplorer(await createViewOf("device", [ch]));
      await findHeading(first.device.name, 1);
      await findHeading(second.device.name, 1);
      expect(listed()).toEqual([ch.name, ch.name]);
      for (const [{ tsk }, port] of [
        [first, "AIN0"],
        [second, "AIN7"],
      ] as const) {
        const line = screen
          .getAllByRole("listitem", { name: ch.name })
          .find((item) => within(item).queryByText(port) != null);
        assertDefined(line);
        expect(within(line).getByText(tsk.name)).toBeVisible();
      }
    });

    it("should follow a rename of the device", async () => {
      const ch = await createVirtualChannel(client);
      const { device } = await createRead([[ch, "AIN0"]]);
      await renderExplorer(await createViewOf("device", [ch]));
      await findHeading(device.name, 1);
      const name = uniqueName("renamed");
      await client.labjack.devices.rename(device.key, name);
      await findHeading(name, 1);
    });
  });

  describe("group by task", () => {
    it("should open the task of a group from its heading", async () => {
      const ch = await createVirtualChannel(client);
      const { device, tsk } = await createRead([[ch, "AIN0"]]);
      await renderExplorer(await createViewOf("task", [ch]));
      await findHeading(tsk.name, 1);
      const line = within(await findLine(ch));
      expect(line.getByText(device.name)).toBeVisible();
      expect(line.queryByText(tsk.name)).toBeNull();
      fireEvent.click(screen.getByRole("button", { name: `Open ${tsk.name}` }));
      expect(openTask).toHaveBeenLastCalledWith(tsk.name);
    });

    it("should list a channel under each task that uses it, and rename the line clicked", async () => {
      const [ch, other] = [
        await createVirtualChannel(client),
        await createVirtualChannel(client),
      ];
      const first = await createRead([[ch, "AIN0"]]);
      const second = await createRead([
        [ch, "AIN0"],
        [other, "AIN1"],
      ]);
      await renderExplorer(await createViewOf("task", [ch, other]));
      await findHeading(first.tsk.name, 1);
      await findHeading(second.tsk.name, 2);
      const lines = screen.getAllByRole("listitem", { name: ch.name });
      expect(lines).toHaveLength(2);
      fireEvent.contextMenu(lines[1]);
      fireEvent.click(await screen.findByText("Rename"));
      await waitFor(() => expect(lines[1].contains(document.activeElement)).toBe(true));
    });

    it("should keep a channel selected when the grouping changes", async () => {
      const ch = await createVirtualChannel(client);
      await createRead([[ch, "AIN0"]]);
      await createRead([[ch, "AIN0"]]);
      await renderExplorer(await createViewOf("task", [ch]));
      const lines = await screen.findAllByRole("listitem", { name: ch.name });
      expect(lines).toHaveLength(2);
      for (const line of lines) fireEvent.click(within(line).getByRole("checkbox"));
      await screen.findByText("2 selected");
      fireEvent.click(screen.getByRole("button", { name: /^Group by/ }));
      fireEvent.click(await screen.findByRole("option", { name: "No grouping" }));
      await screen.findByText("1 selected");
      expect((await checkboxOf(ch)).checked).toBe(true);
    });

    it("should keep a channel selected when the group of its line goes", async () => {
      const ch = await createVirtualChannel(client);
      const { tsk: kept } = await createRead([[ch, "AIN0"]]);
      const { tsk: gone } = await createRead([[ch, "AIN0"]]);
      await renderExplorer(await createViewOf("task", [ch]));
      const lines = await screen.findAllByRole("listitem", { name: ch.name });
      expect(lines).toHaveLength(2);
      for (const line of lines) fireEvent.click(within(line).getByRole("checkbox"));
      await screen.findByText("2 selected");
      await client.tasks.delete(gone.key);
      await screen.findByText("1 selected");
      await findHeading(kept.name, 1);
      expect((await checkboxOf(ch)).checked).toBe(true);
    });

    it("should move a channel out of the group of a task that is deleted", async () => {
      const ch = await createVirtualChannel(client);
      const { tsk } = await createRead([[ch, "AIN0"]]);
      await renderExplorer(await createViewOf("task", [ch]));
      await findHeading(tsk.name, 1);
      await client.tasks.delete(tsk.key);
      await findHeading("No known task", 1);
    });

    it("should hold the calculated channels in a group of their own", async () => {
      const source = await createVirtualChannel(client);
      const { output } = await client.calculations.create({
        name: uniqueName("calc"),
        expression: `return ${source.handle} * 2`,
      });
      const calculated = await client.channels.retrieve(output);
      await renderExplorer(await createViewOf("task", [source, calculated]));
      await findHeading("Calculated", 1);
      await findHeading("No known task", 1);
      expect(listed()).toEqual([calculated.name, source.name]);
    });
  });

  describe("no grouping", () => {
    it("should list the channels by name, each with the path of its folder", async () => {
      const { outer, inner, zulu, alpha } = await createGrouped();
      await renderExplorer(await createView("none", { within: [inner.key] }));
      const first = await findLine(alpha);
      expect(listed()).toEqual([alpha.name, zulu.name]);
      expect(within(first).getByText(`${outer.handle}.${inner.handle}`)).toBeVisible();
    });

    it("should list a channel once, and count the tasks and devices that use it", async () => {
      const ch = await createVirtualChannel(client);
      const { tsk } = await createRead([[ch, "AIN0"]]);
      await createRead([[ch, "AIN7"]]);
      await renderExplorer(await createViewOf("none", [ch]));
      const line = within(await findLine(ch));
      expect(await line.findByText("2 tasks")).toBeVisible();
      expect(line.getByText("2 devices")).toBeVisible();
      search(`${tsk.name} AIN0`);
      await waitFor(() => expect(listed()).toEqual([ch.name]));
    });
  });

  describe("largest first", () => {
    /** Creates a channel for each count, which holds 8 bytes for each sample. */
    const createSized = async (
      counts: number[],
      props: Partial<channel.New> = {},
    ): Promise<channel.Channel[]> => {
      const tok = uniqueToken();
      const channels = await client.channels.create(
        counts.map((_, i) => ({
          name: `${"abcdef"[i]}_${tok}`,
          dataType: DataType.FLOAT64,
          ...props,
        })),
      );
      const start = TimeStamp.now().sub(TimeSpan.hours(1));
      await Promise.all(
        channels.map(async ({ key }, i) => {
          const samples = Array.from({ length: counts[i] }, (_, n) => n);
          if (samples.length === 0) return;
          const time = samples.map((n) => start.add(TimeSpan.milliseconds(n)));
          await client.write(start, { time, [key]: samples });
        }),
      );
      return channels;
    };

    const createSizedView = async (
      grouping: view.ChannelGrouping,
      channels: channel.Channel[],
    ): Promise<view.View> =>
      await createTestView(client, {
        name: uniqueName("view"),
        type: "channel",
        where: { key: { in: channels.map(({ key }) => key) } },
        sort: "largest",
        grouping,
      });

    const findSize = async (ch: channel.Channel, size: string): Promise<HTMLElement> =>
      await within(await findLine(ch)).findByText(size);

    it("should list each channel with its size, and those with no data last", async () => {
      const [none, small, large] = await createSized([0, 100, 400]);
      const live = await createVirtualChannel(client);
      await renderExplorer(await createViewOf("none", [none, small, large, live]));
      await waitFor(() => expect(listed()).toHaveLength(4));
      await sortBy("Largest first");
      await findSize(large, "3.2 KB");
      await findSize(small, "800 B");
      await findSize(none, "No data");
      expect(within(await findLine(live)).queryByText("No data")).toBeNull();
      expect(listed()).toEqual([large, small, none, live].map(({ name }) => name));
      await sortBy("Name");
      await waitFor(() => expect(screen.queryByText("3.2 KB")).toBeNull());
      expect(listed().slice(0, 3)).toEqual([none, small, large].map((ch) => ch.name));
    });

    it("should list channels whose sizes read the same in order of name", async () => {
      const [small, first, second] = await createSized([2_510, 2_550, 2_551]);
      await renderExplorer(await createSizedView("none", [small, first, second]));
      await findSize(small, "20.1 KB");
      await findSize(first, "20.4 KB");
      await findSize(second, "20.4 KB");
      expect(listed()).toEqual([first, second, small].map(({ name }) => name));
    });

    it("should put the folder that holds the most first, with its total", async () => {
      const first = await createChannelGroup(client);
      const second = await createChannelGroup(client);
      const [alone] = await createSized([400], { group: first.key });
      const together = await createSized([200, 300], { group: second.key });
      await renderExplorer(await createSizedView("folder", [alone, ...together]));
      await findSize(alone, "3.2 KB");
      const [small, large] = together;
      expect(listed()).toEqual([large, small, alone].map(({ name }) => name));
      const list = within(screen.getByRole("list", { name: "Channels" }));
      const total = list.getByText("4 KB");
      expect(isAbove(total, await findLine(large))).toBe(true);
      const size = await findSize(large, "2.4 KB");
      expectNear(
        total.getBoundingClientRect().right,
        size.getBoundingClientRect().right,
      );
    });

    it("should list the channels of a device by size, not by port", async () => {
      const [small, large] = await createSized([100, 400]);
      const { device } = await createRead([
        [small, "AIN0"],
        [large, "AIN1"],
      ]);
      await renderExplorer(await createSizedView("device", [small, large]));
      await findHeading(device.name, 2);
      await findSize(large, "3.2 KB");
      expect(listed()).toEqual([large.name, small.name]);
    });

    it("should count a channel of two groups once in the size of the selection", async () => {
      const [ch, other] = await createSized([400, 100]);
      await createRead([[ch, "AIN0"]]);
      await createRead([
        [ch, "AIN0"],
        [other, "AIN1"],
      ]);
      await renderExplorer(await createSizedView("device", [ch, other]));
      await waitFor(() => expect(listed()).toHaveLength(3));
      fireEvent.click(await checkboxOf(other));
      await screen.findByText("1 selected, 800 B");
      for (const line of screen.getAllByRole("listitem", { name: ch.name }))
        fireEvent.click(within(line).getByRole("checkbox"));
      await screen.findByText("3 selected, 4 KB");
      await sortBy("Name");
      await screen.findByText("3 selected");
    });

    it("should show the size after a delete of the data", async () => {
      const [small, large] = await createSized([100, 400]);
      await renderExplorer(await createSizedView("none", [small, large]));
      fireEvent.contextMenu(await findSize(large, "3.2 KB"));
      fireEvent.click(await screen.findByText("Delete data"));
      fireEvent.click(await screen.findByText("All time"));
      // The delete also takes the timestamps, which are as large as the samples.
      const button = await waitFor(() => {
        const found = findButton(/^Delete 6.4 KB/);
        expect(found.getAttribute("aria-disabled")).toBeNull();
        return found;
      });
      await act(async () => {
        fireEvent.click(button);
      });
      await findSize(large, "No data");
      expect(listed()).toEqual([small.name, large.name]);
    });

    it("should read no sizes in order of name", async () => {
      const [ch] = await createSized([100]);
      const viewer = createTestClient();
      const { sent, release } = holdRequests(viewer, "/frame/disk-usage");
      await renderExplorer(await createViewOf("none", [ch]), { viewer });
      // The newest value comes after a read of the sizes would have started.
      await within(await findLine(ch)).findByText("99.0");
      expect(sent()).toBe(0);
      await sortBy("Largest first");
      await waitFor(() => expect(sent()).toBe(1));
      release();
      await findSize(ch, "800 B");
    });

    it("should say that it cannot read the sizes, and read them again", async () => {
      const [small, large] = await createSized([100, 400]);
      const viewer = createTestClient();
      let fails = true;
      failRequests(
        viewer,
        (target) => fails && target === "/frame/disk-usage",
        new Error("down"),
      );
      await renderExplorer(await createSizedView("none", [small, large]), { viewer });
      await screen.findByText("Failed to read the saved data");
      // The explorer reads the channels and their sizes apart, so either can be first.
      await waitFor(() => expect(listed()).toEqual([small.name, large.name]));
      fails = false;
      fireEvent.click(screen.getByText("Try again"));
      await findSize(large, "3.2 KB");
      expect(screen.queryByText("Failed to read the saved data")).toBeNull();
      expect(listed()).toEqual([large.name, small.name]);
    });

    it("should fill each bar against the largest channel, also when a search hides it", async () => {
      const [small, large] = await createSized([100, 400]);
      await renderExplorer(await createSizedView("none", [small, large]));
      const findFill = async (ch: channel.Channel, size: string): Promise<string> => {
        const { previousElementSibling: bar } = await findSize(ch, size);
        assertDefined(bar, "no bar");
        return getComputedStyle(bar).backgroundImage;
      };
      expect(await findFill(large, "3.2 KB")).toContain("100%");
      expect(await findFill(small, "800 B")).toContain("25%");
      search(small.name);
      await waitFor(() => expect(listed()).toEqual([small.name]));
      expect(await findFill(small, "800 B")).toContain("25%");
    });

    it("should give up the bar before the size in a narrow pane", async () => {
      const [ch] = await createSized([100]);
      await renderExplorer(await createSizedView("none", [ch]), { width: 400 });
      const size = await findSize(ch, "800 B");
      expect(size).toBeVisible();
      expect(size.previousElementSibling).not.toBeVisible();
    });
  });

  describe("search", () => {
    it("should find a channel by its port, its device, and its task", async () => {
      const [a, b] = [
        await createVirtualChannel(client),
        await createVirtualChannel(client),
      ];
      const { device, tsk } = await createRead([
        [a, "AIN10"],
        [b, "AIN11"],
      ]);
      await renderExplorer(await createViewOf("none", [a, b]));
      await findLine(b);
      for (const name of [device.name, tsk.name]) {
        search(`${name} AIN11`);
        await waitFor(() => expect(listed()).toEqual([b.name]));
        search("");
        await waitFor(() => expect(listed()).toHaveLength(2));
      }
    });

    it("should find a channel by a term with a typo when nothing matches as typed", async () => {
      const { inner, zulu, alpha } = await createGrouped();
      await renderExplorer(await createView("none", { within: [inner.key] }));
      await findLine(zulu);
      search("aloha");
      await waitFor(() => expect(listed()).toEqual([alpha.name]));
    });
  });

  describe("create", () => {
    it("should open the channel dialog from its button", async () => {
      await renderExplorer();
      fireEvent.click(await screen.findByRole("button", { name: "Create channel" }));
      expect(await screen.findByPlaceholderText("Channel name")).toBeTruthy();
    });

    it("should offer nothing to create when no channel matches a search", async () => {
      await renderExplorer();
      search(uniqueName("absent"));
      const empty = (await screen.findByText("No channels match")).parentElement;
      assertDefined(empty);
      expect(within(empty).queryByText("Create channel")).toBeNull();
    });
  });

  describe("line", () => {
    it("should open the page of the channel on a plain click", async () => {
      const ch = await createVirtualChannel(client);
      const store = await renderExplorer(await createViewOf("none", [ch]));
      fireEvent.click(await findLine(ch));
      await waitFor(async () => {
        const tab = await resolveFocusedTab(store, client);
        expect(tab.variant === "resource" ? tab.resource : null).toEqual(
          channel.resourceID(ch.key),
        );
      });
    });

    it("should select the channel on a click of its checkbox", async () => {
      const ch = await createVirtualChannel(client);
      const shown = await createViewOf("none", [ch]);
      const store = await renderExplorer(shown);
      fireEvent.click(await checkboxOf(ch));
      await waitFor(async () => expect((await checkboxOf(ch)).checked).toBe(true));
      const tab = await resolveFocusedTab(store, client);
      expect(tab.variant === "resource" ? tab.resource : null).toEqual(
        view.resourceID(shown.key),
      );
    });

    it("should act on every selected channel, those that are not drawn included", async () => {
      const tok = uniqueToken();
      const channels = await client.channels.create(
        Array.from({ length: 80 }, (_, i) => ({
          name: `many_${tok}_${i}`,
          dataType: DataType.FLOAT32,
          virtual: true,
        })),
      );
      const folder = await createChannelGroup(client);
      await renderExplorer(await createViewOf("none", channels));
      const [first] = channels;
      fireEvent.click(await checkboxOf(first));
      await screen.findByText("1 selected");
      fireEvent.contextMenu(await findLine(first));
      fireEvent.click(await screen.findByText("Select all"));
      await screen.findByText("80 selected");
      expect(listed().length).toBeLessThan(80);
      fireEvent.contextMenu(await findLine(first));
      await screen.findByText("Move to folder");
      const folders = await openSubmenu("Move to folder");
      await pickOption(folder.name, "Search folders...", folders);
      await waitFor(() => expect(screen.queryByText("Reload Console")).toBeNull());
      await waitFor(async () => {
        const moved = await client.channels.retrieve(channels.map(({ key }) => key));
        expect(moved.filter((ch) => ch.group === folder.key)).toHaveLength(80);
      });
    });

    it("should select every channel with Mod+A, and none with Escape", async () => {
      const { zulu, alpha } = await createGrouped();
      await renderExplorer(await createViewOf("folder", [zulu, alpha]));
      await findLine(alpha);
      fireEvent.keyDown(document.body, { key: "a", code: "KeyA", ctrlKey: true });
      fireEvent.keyUp(document.body, { key: "a", code: "KeyA" });
      await screen.findByText("2 selected");
      fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
      await waitFor(() => expect(screen.queryByText("2 selected")).toBeNull());
    });

    it("should clear the search on the first Escape and the selection on the next", async () => {
      const ch = await createVirtualChannel(client);
      await renderExplorer(await createViewOf("none", [ch]));
      fireEvent.click(await checkboxOf(ch));
      await screen.findByText("1 selected");
      search(ch.name);
      const input = screen.getByPlaceholderText<HTMLInputElement>("Search channels...");
      const escape = { key: "Escape", code: "Escape" };
      fireEvent.keyDown(input, escape);
      fireEvent.keyUp(input, escape);
      await waitFor(() => expect(input.value).toBe(""));
      expect(screen.getByText("1 selected")).toBeTruthy();
      fireEvent.keyDown(document.body, escape);
      await waitFor(() => expect(screen.queryByText("1 selected")).toBeNull());
    });

    it("should take a deleted channel out of the selection", async () => {
      const [kept, gone] = await Promise.all([
        createVirtualChannel(client),
        createVirtualChannel(client),
      ]);
      await renderExplorer(await createViewOf("none", [kept, gone]));
      fireEvent.click(await checkboxOf(kept));
      fireEvent.click(await checkboxOf(gone));
      await screen.findByText("2 selected");
      // A search hides the channel that stays selected.
      search(gone.name);
      await waitFor(() => expect(listed()).toEqual([gone.name]));
      await client.channels.delete(gone.key);
      await screen.findByText("1 selected");
      search("");
      expect((await checkboxOf(kept)).checked).toBe(true);
    });

    it("should clear the selection from its count", async () => {
      const ch = await createVirtualChannel(client);
      await renderExplorer(await createViewOf("none", [ch]));
      fireEvent.click(await checkboxOf(ch));
      fireEvent.click(await screen.findByText("1 selected"));
      await waitFor(async () => expect((await checkboxOf(ch)).checked).toBe(false));
      expect(screen.queryByText("1 selected")).toBeNull();
    });

    it("should drag every selected channel with the line", async () => {
      const { inner, zulu, alpha } = await createGrouped();
      await renderExplorer(await createView("folder", { within: [inner.key] }));
      fireEvent.click(await checkboxOf(alpha));
      fireEvent.click(await checkboxOf(zulu));
      await waitFor(async () => expect((await checkboxOf(zulu)).checked).toBe(true));
      fireEvent.dragStart(await findLine(zulu), { dataTransfer: new DataTransfer() });
      const preview = document.querySelector(".lyra-haul__layer .lyra-haul-preview");
      expect(preview?.textContent).toContain(zulu.name);
      expect(preview?.textContent).toContain("2");
    });

    it("should open the task that a channel comes from", async () => {
      const ch = await createVirtualChannel(client);
      const { tsk } = await createRead([[ch, "AIN0"]]);
      await renderExplorer(await createViewOf("none", [ch]));
      fireEvent.click(await screen.findByRole("button", { name: tsk.name }));
      expect(openTask).toHaveBeenLastCalledWith(tsk.name);
    });

    it("should list what else uses the channel", async () => {
      const ch = await createVirtualChannel(client);
      const output = await createVirtualChannel(client);
      const program = await client.arcs.create({
        name: uniqueName("program"),
        type: "automation",
        source: {
          mode: "text",
          text: { raw: `${ch.handle} * 2.0 -> ${output.handle}` },
        },
      });
      await renderExplorer(await createViewOf("none", [ch]));
      const line = within(await findLine(ch));
      const count = await line.findByRole("button", { name: "1" });
      await act(async () => {
        fireEvent.click(count);
      });
      expect(await screen.findByText(program.name)).toBeVisible();
    });

    it("should give up the task, then the port, before the name in a narrow pane", async () => {
      const ch = await createVirtualChannel(client);
      const { device, tsk } = await createRead([[ch, "AIN0"]]);
      const shown = await createViewOf("none", [ch]);
      await renderExplorer(shown, { width: 600 });
      const line = within(await findLine(ch));
      expect(line.getByText(tsk.name)).not.toBeVisible();
      expect(line.getByText(device.name)).not.toBeVisible();
      expect(line.getByText("AIN0")).toBeVisible();
      expect(line.getByText(ch.name)).toBeVisible();
    });
  });

  describe("readout", () => {
    /** Creates a stored channel whose newest sample is the value. */
    const createSampled = async (value: number): Promise<channel.Channel> => {
      const ch = await newStoredChannel(client);
      const time = TimeStamp.now().sub(TimeSpan.minutes(5));
      await client.write(time, ch.key, value, { time });
      return ch;
    };

    it("should show the newest value of a channel, and how old it is", async () => {
      const ch = await createSampled(42.25);
      await renderExplorer(await createViewOf("none", [ch]));
      const value = await within(await findLine(ch)).findByText("42.3");
      fireEvent.pointerOver(value, { pointerType: "mouse" });
      const tooltip = await screen.findByRole("tooltip");
      expect(tooltip.textContent).toMatch(/^Last sample .*5.* ago$/);
    });

    it("should read the values of only the lines near the screen", async () => {
      const channels = await client.channels.create(
        Array.from({ length: 80 }, () => ({
          name: uniqueName("stored"),
          dataType: DataType.FLOAT32,
        })),
      );
      const read = vi.spyOn(client, "readLatest");
      onTestFinished(() => read.mockRestore());
      await renderExplorer(await createViewOf("none", channels));
      await waitFor(() => expect(read).toHaveBeenCalled());
      const [[keys]] = read.mock.calls;
      expect(keys).toHaveLength(listed().length);
      expect(listed().length).toBeLessThan(80);
    });

    it("should show the other values when a calculation on screen fails", async () => {
      const ch = await createSampled(42.25);
      const { output } = await createFailedCalculation(client);
      await renderExplorer(await createViewOf("none", [ch, output]));
      expect(await within(await findLine(ch)).findByText("42.3")).toBeVisible();
    });

    it("should not read the values of a user with no access to them", async () => {
      const ch = await createSampled(42.25);
      const reader = await createTestClientWithGrants(client, {
        retrieve: [
          channel.TYPE_RESOURCE_ID,
          view.TYPE_RESOURCE_ID,
          panel.TYPE_RESOURCE_ID,
        ],
      });
      const { sent } = holdRequests(reader, "/frame/read");
      await renderExplorer(await createViewOf("none", [ch]), { viewer: reader });
      await findLine(ch);
      await act(async () => {});
      expect(sent()).toBe(0);
      expect(screen.queryByText("42.3")).toBeNull();
    });
  });

  describe("filter", () => {
    it("should not say that the groups of a filter are deleted while it reads them", async () => {
      const { inner } = await createGrouped();
      const shown = await createView("none", { within: [inner.key] });
      // A new client has no groups cached, so the chip reads them from the Core.
      const viewer = createTestClient();
      await viewer.connect();
      const { release, sent } = holdRequests(viewer, "/group/retrieve");
      await renderExplorer(shown, { viewer });
      await waitFor(() => expect(sent()).toBeGreaterThan(0));
      expect(screen.queryByText("Deleted folder")).toBeNull();
      release();
      expect(await screen.findByText(inner.name)).toBeTruthy();
    });

    it("should say that the groups of a filter are unavailable when it cannot read them", async () => {
      const { inner } = await createGrouped();
      const shown = await createView("none", { within: [inner.key] });
      const viewer = createTestClient();
      await viewer.connect();
      // A late frame of a write to a group makes the viewer read it again in the
      // background, and the viewer drops a read that fails because the Core is
      // unreachable.
      failRequests(viewer, "/group/retrieve", new Unreachable());
      await renderExplorer(shown, { viewer });
      expect(await screen.findByText("Unavailable folder")).toBeTruthy();
      expect(screen.queryByText("Deleted folder")).toBeNull();
    });

    it("should say that no channels match a filter of a deleted group, and clear it", async () => {
      await createGrouped();
      const gone = await createChannelGroup(client);
      const shown = await createView("folder", { within: [gone.key] });
      await client.groups.delete(gone.key);
      await renderExplorer(shown);
      expect(await screen.findByText("Deleted folder")).toBeTruthy();
      await screen.findByText("No channels match the filter");
      fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
      await waitFor(() => expect(screen.queryByText("Deleted folder")).toBeNull());
      await waitFor(() => expect(screen.queryByText(/^No channels/)).toBeNull());
      await waitFor(async () => {
        const stored = await createTestClient().views.retrieve(shown.key);
        expect(stored.where).toBeUndefined();
      });
    });

    it("should show the channels in the groups under a group that the filter picks", async () => {
      const { outer, zulu, alpha } = await createGrouped();
      await renderExplorer(await createView("none"));
      fireEvent.click(await screen.findByRole("button", { name: "Filter" }));
      fireEvent.click(await screen.findByRole("menuitem", { name: "Folder" }));
      const picker = await screen.findByRole("dialog", { name: "Folders" });
      await pickOption(outer.name, "Search folders...", picker);
      const list = await screen.findByRole("list", { name: "Channels" });
      await waitFor(() =>
        expect(
          within(list)
            .getAllByRole("listitem")
            .map((item) => item.getAttribute("aria-label")),
        ).toEqual([alpha.name, zulu.name]),
      );
    });

    it("should show why the channels could not be read", async () => {
      const { inner } = await createGrouped();
      const shown = await createView("folder", { within: [inner.key] });
      const viewer = createTestClient();
      await viewer.connect();
      // Only the query of the view, since other specs change channels at the same time.
      failRequests(
        viewer,
        (target, req) =>
          target === "/channel/retrieve" && JSON.stringify(req).includes(inner.key),
        new Error("channel read failed"),
      );
      await renderExplorer(shown, { viewer });
      await screen.findByText("Failed to list channels");
      expect(
        screen.getByText("Failed to retrieve channels: channel read failed"),
      ).toBeTruthy();
    });
  });

  describe("rename", () => {
    it("should rename a channel from the context menu of its line", async () => {
      const { inner, alpha } = await createGrouped();
      await renderExplorer(await createView("none", { within: [inner.key] }));
      const name = await renameLine(alpha);
      await expect
        .poll(async () => (await client.channels.retrieve(alpha.key)).name)
        .toBe(name);
    });

    it("should ask before a rename edits a program that names the channel", async () => {
      const ch = await createVirtualChannel(client);
      const program = await createProgram(client, ch.name);
      await renderExplorer(await createView("none", { key: { in: [ch.key] } }));
      const name = await renameLine(ch);
      const dialog = await screen.findByRole("dialog");
      await within(dialog).findByText(`Rename channel ${ch.name} to ${name}`);
      await waitFor(() =>
        expect(findLastButton("Rename").getAttribute("aria-disabled")).toBeNull(),
      );
      fireEvent.click(findLastButton("Rename"));
      await waitFor(async () => {
        expect((await client.channels.retrieve(ch.key)).name).toBe(name);
        expect(await readProgram(client, program)).toBe(programText(name));
      });
    });

    it("should show the old name again when the user cancels a rename", async () => {
      const ch = await createVirtualChannel(client);
      await createProgram(client, ch.name);
      await renderExplorer(await createView("none", { key: { in: [ch.key] } }));
      const name = await renameLine(ch);
      await screen.findByRole("region", { name: "Text edited to the new handle" });
      fireEvent.click(findLastButton("Cancel"));
      const line = await screen.findByRole("listitem", { name: ch.name });
      await waitFor(() => expect(within(line).queryByText(name)).toBeNull());
      expect((await client.channels.retrieve(ch.key)).name).toBe(ch.name);
    });

    it("should rename at once and keep a handle that a person set", async () => {
      const ch = await client.channels.create({
        name: uniqueName("inlet"),
        handle: uniqueName("set"),
        dataType: "float64",
        virtual: true,
      });
      const program = await createProgram(client, ch.handle);
      await renderExplorer(await createView("none", { key: { in: [ch.key] } }));
      const name = await renameLine(ch);
      await waitFor(async () =>
        expect(await client.channels.retrieve(ch.key)).toMatchObject({
          name,
          handle: ch.handle,
        }),
      );
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(await readProgram(client, program)).toBe(programText(ch.handle));
    });

    it("should ask before a new handle edits a program that names the channel", async () => {
      const ch = await createVirtualChannel(client);
      const program = await createProgram(client, ch.handle);
      await renderExplorer(await createView("none", { key: { in: [ch.key] } }));
      fireEvent.contextMenu(await findLine(ch));
      fireEvent.click(await screen.findByText("Change handle"));
      const handle = uniqueName("changed");
      fireEvent.change(await findHandleField(), { target: { value: handle } });
      fireEvent.click(findLastButton("Save"));
      await screen.findByText(`Change handle of channel ${ch.handle} to ${handle}`);
      await waitFor(() =>
        expect(findLastButton("Change").getAttribute("aria-disabled")).toBeNull(),
      );
      fireEvent.click(findLastButton("Change"));
      await waitFor(async () => {
        expect((await client.channels.retrieve(ch.key)).handle).toBe(handle);
        expect(await readProgram(client, program)).toBe(programText(handle));
      });
    });
  });

  describe("status", () => {
    it("should show the message and description of a calculation's status", async () => {
      const { output, description } = await createFailedCalculation(client);
      await renderExplorer(await createView("none"));
      search(output.name);
      await waitFor(() => expect(listed()).toEqual([output.name]));
      const indicator = await waitFor(() => {
        const icon = screen
          .getByRole("listitem", { name: output.name })
          .querySelector(".lyra-icon--status-concentric");
        assertDefined(icon);
        return icon;
      });
      fireEvent.pointerOver(indicator, { pointerType: "mouse" });
      const tooltip = await screen.findByRole("tooltip");
      await waitFor(() => {
        expect(tooltip.textContent).toContain("Failed to compile calculation");
        expect(tooltip.textContent).toContain(description);
      });
    });

    it("should show a calculated channel with no status to a reader that cannot read the calculation", async () => {
      const { output } = await createFailedCalculation(client);
      const reader = await createTestClientWithGrants(client, {
        retrieve: [
          channel.TYPE_RESOURCE_ID,
          view.TYPE_RESOURCE_ID,
          panel.TYPE_RESOURCE_ID,
        ],
      });
      const read = await reader.channels.retrieve(output.key);
      expect(read.payload.calculation).toBeUndefined();
      await renderExplorer(await createView("none"), { viewer: reader });
      search(output.name);
      await waitFor(() => expect(listed()).toEqual([output.name]));
      const line = await findLine(output);
      await waitFor(() =>
        expect(line.querySelector(".lyra-icon--calculation")).not.toBeNull(),
      );
      expect(line.querySelector(".lyra-icon--status-concentric")).toBeNull();
    });
  });

  describe("stored view", () => {
    it.each<[string, channel.Where, string, string, string]>([
      [
        "one data type",
        { dataType: { eq: DataType.FLOAT32 } },
        "Data type",
        "is",
        "float32",
      ],
      [
        "two data types",
        { dataType: { in: [DataType.FLOAT32, DataType.UINT8] } },
        "Data type",
        "is any of",
        "float32, uint8",
      ],
      ["virtual channels", { virtual: true }, "Kind", "is", "Virtual"],
      [
        "channels that are not virtual",
        { virtual: false },
        "Kind",
        "is not",
        "Virtual",
      ],
    ])(
      "should show the chip of a stored view that keeps %s",
      async (_, where, name, operator, value) => {
        await renderExplorer(await createView("none", where));
        const remove = await screen.findByRole("button", {
          name: `Remove ${name} filter`,
        });
        await waitFor(() =>
          expect(remove.parentElement?.textContent).toBe(`${name}${operator}${value}`),
        );
      },
    );

    it("should save the sort and the grouping to the view", async () => {
      const shown = await createView("folder");
      await renderExplorer(shown);
      await sortBy("Largest first");
      fireEvent.click(await screen.findByRole("button", { name: /^Group by/ }));
      fireEvent.click(await screen.findByRole("option", { name: "Device" }));
      await waitFor(async () => {
        const saved = await client.views.retrieve({ key: shown.key });
        if (saved.type !== "channel") throw new Error("not a channel view");
        expect(saved).toMatchObject({ sort: "largest", grouping: "device" });
      });
    });
  });
});
