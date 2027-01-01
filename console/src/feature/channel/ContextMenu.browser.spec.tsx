// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  DataType,
  lineplot,
  NotFoundError,
  project,
} from "@synnaxlabs/client";
import {
  createChannelGroup,
  createPanelProject,
  createTestClient,
  holdRequests,
  newStoredChannel,
} from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";

import { Channel } from "@/feature/channel";
import { createVirtualChannel, waitForDelete } from "@/feature/channel/testutil";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { findDownloadDialog } from "@/platform/framer/testutil";
import { findLastEnabledButton } from "@/platform/modals/testutil";
import { Panel } from "@/platform/panel";
import { focusResource } from "@/platform/panel/testutil";
import { findOption } from "@/platform/picker/testutil";
import {
  createResource,
  findModalButton,
  renderResourceMenu,
} from "@/platform/tree/testutil";
import {
  createTestClientWithGrants,
  isPlutoDisabled,
  openSubmenu,
  pickOption,
  resolveFocusedTab,
  resolvePendingOpen,
  selectTestProject,
} from "@/testutil";

const client = createTestClient();

const createChannel = async () =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.TIMESTAMP,
  });

describe("Channel.ContextMenu", () => {
  it("should act on the channel from its key alone", async () => {
    const ch = await createChannel();
    const onRename = vi.fn();
    await renderResourceMenu(
      <Channel.ContextMenu keys={[ch.key]} onRename={onRename} />,
      {
        client,
      },
    );
    fireEvent.click(await screen.findByText("Rename"));
    expect(onRename).toHaveBeenCalledWith(expect.objectContaining({ key: ch.key }));
    for (const item of [
      "Move to folder",
      "Copy",
      "Download data",
      "Delete data",
      "Delete",
    ])
      expect(screen.getByText(item)).toBeTruthy();
  });

  describe("rename with no name to edit in place", () => {
    const openRename = async (ch: channel.Channel): Promise<HTMLElement> => {
      await renderResourceMenu(<Channel.ContextMenu keys={[ch.key]} />, { client });
      fireEvent.click(await screen.findByText("Rename"));
      return await screen.findByRole("textbox");
    };

    it("should rename the channel through a dialog that holds its name", async () => {
      const ch = await createChannel();
      const input = await openRename(ch);
      expect(input).toHaveValue(ch.name);
      const name = uniqueName("renamed");
      fireEvent.change(input, { target: { value: name } });
      fireEvent.click(screen.getByRole("button", { name: "Save" }));
      await waitFor(async () =>
        expect((await client.channels.retrieve(ch.key)).name).toBe(name),
      );
    });

    it("should show a taken name in the dialog and rename to a free one", async () => {
      const [ch, taken] = [await createChannel(), await createChannel()];
      const input = await openRename(ch);
      fireEvent.change(input, { target: { value: taken.name } });
      fireEvent.click(screen.getByRole("button", { name: "Save" }));
      await screen.findByText(
        new RegExp(`^A channel named ${taken.name} already exists`),
      );
      const name = uniqueName("free");
      fireEvent.change(input, { target: { value: name } });
      fireEvent.click(await findLastEnabledButton("Save"));
      await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
      expect((await client.channels.retrieve(ch.key)).name).toBe(name);
    });

    it("should leave Rename out when the surface replaces it", async () => {
      const ch = await createChannel();
      await renderResourceMenu(
        <Channel.ContextMenu keys={[ch.key]} replacedItems={["rename"]} />,
        { client },
      );
      // Move to folder needs the same grant as Rename.
      expect(await screen.findByText("Move to folder")).toBeTruthy();
      expect(screen.queryByText("Rename")).toBeNull();
    });

    it("should leave Rename out for several channels", async () => {
      const channels = [await createChannel(), await createChannel()];
      await renderResourceMenu(
        <Channel.ContextMenu keys={channels.map(({ key }) => key)} />,
        { client },
      );
      expect(await screen.findByText("Move to folder")).toBeTruthy();
      expect(screen.queryByText("Rename")).toBeNull();
    });
  });

  it("should show before the Core tells what uses the channel", async () => {
    const ch = await createChannel();
    const subject = createTestClient();
    const { sent } = holdRequests(
      subject,
      (target, req) =>
        target === "/channel/retrieve" &&
        (req as channel.RetrieveRequest).includeUses === true,
    );
    await renderResourceMenu(<Channel.ContextMenu keys={[ch.key]} />, {
      client: subject,
    });
    expect(await screen.findByText("Delete")).toBeTruthy();
    expect(sent()).toBe(1);
  });

  it("should leave Rename out for a built-in channel", async () => {
    // Clients cannot create built-in channels, so this reads one the Core made.
    const [builtin] = await client.channels.retrieve({ builtin: true, limit: 1 });
    assertDefined(builtin);
    await renderResourceMenu(
      <Channel.ContextMenu
        keys={[builtin.key]}
        onRename={() => {}}
        editMenuItems="Edit items"
      />,
      { client },
    );
    // The edit items wait for the update grant too, so the grant does not hide Rename.
    expect(await screen.findByText("Edit items")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
  });

  it("should keep the items of the surface for a deleted channel", async () => {
    const ch = await createChannel();
    await client.channels.delete(ch.key);
    await renderResourceMenu(
      <Channel.ContextMenu keys={[ch.key]} primaryMenuItems="Surface items" />,
      { client },
    );
    expect(await screen.findByText("Surface items")).toBeTruthy();
    expect(screen.queryByText("Copy")).toBeNull();
  });

  it("should delete the channel from the Core through the impact dialog", async () => {
    const ch = await createChannel();
    await renderResourceMenu(<Channel.ContextMenu keys={[ch.key]} />, { client });
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText(`Delete channel ${ch.name}`);
    await waitForDelete();
    fireEvent.click(findModalButton("Delete"));
    await waitFor(async () => {
      await expect(client.channels.retrieve(ch.key)).rejects.toSatisfy((e) =>
        NotFoundError.matches(e),
      );
    });
  });

  describe("Move to folder", () => {
    const openFolders = async (channels: channel.Channel[]): Promise<HTMLElement> => {
      await renderResourceMenu(
        <Channel.ContextMenu keys={channels.map(({ key }) => key)} />,
        { client },
      );
      await screen.findByText("Move to folder");
      return await openSubmenu("Move to folder");
    };

    const search = (folders: HTMLElement, term: string): void => {
      fireEvent.change(within(folders).getByPlaceholderText("Search folders..."), {
        target: { value: term },
      });
    };

    const expectGroups = async (
      channels: channel.Channel[],
      expected: string | undefined,
    ): Promise<void> =>
      await waitFor(async () => {
        const moved = await client.channels.retrieve(channels.map(({ key }) => key));
        expect(moved.map((ch) => ch.group ?? undefined)).toEqual(
          channels.map(() => expected),
        );
      });

    it("should move every channel to the folder the user picks", async () => {
      const folder = await createChannelGroup(client);
      const channels = await Promise.all([
        createVirtualChannel(client),
        createVirtualChannel(client),
        createVirtualChannel(client),
      ]);
      const folders = await openFolders(channels);
      await pickOption(folder.name, "Search folders...", folders);
      await expectGroups(channels, folder.key);
    });

    it("should lead with the folder that holds every channel, disabled", async () => {
      const folder = await createChannelGroup(client);
      const channels = await Promise.all([
        createVirtualChannel(client),
        createVirtualChannel(client),
      ]);
      await client.channels.setGroup(
        channels.map(({ key }) => key),
        folder.key,
      );
      const folders = await openFolders(channels);
      const [first] = await within(folders).findAllByRole("option");
      await waitFor(() => expect(first).toHaveTextContent(folder.name));
      expect(isPlutoDisabled(first)).toBe(true);
      expect(within(folders).getAllByText(folder.name)).toHaveLength(1);
    });

    it("should move the channels out of their folders on No folder", async () => {
      const [a, b] = await Promise.all([
        createChannelGroup(client),
        createChannelGroup(client),
      ]);
      const channels = await Promise.all([
        createVirtualChannel(client),
        createVirtualChannel(client),
      ]);
      await client.channels.setGroup([channels[0].key], a.key);
      await client.channels.setGroup([channels[1].key], b.key);
      const folders = await openFolders(channels);
      fireEvent.click(await within(folders).findByText("No folder"));
      await expectGroups(channels, undefined);
    });

    it("should create a folder in the project of the channels and move them there", async () => {
      const projectKey = await createPanelProject(client);
      const channels = await Promise.all([
        createVirtualChannel(client, projectKey),
        createVirtualChannel(client, projectKey),
      ]);
      const folders = await openFolders(channels);
      const name = uniqueName("folder");
      search(folders, name);
      fireEvent.click(await within(folders).findByText(`Create folder "${name}"`));
      await waitFor(async () => {
        const folder = await client.groups.retrieve({ name });
        expect(folder.parent).toEqual(project.resourceID(projectKey));
        await expectGroups(channels, folder.key);
      });
      const moved = await client.channels.retrieve(channels.map(({ key }) => key));
      expect(moved.map((ch) => ch.project)).toEqual([projectKey, projectKey]);
    });

    it("should name the project of a folder that would take the channels out of theirs", async () => {
      const folder = await createChannelGroup(client);
      const channels = [
        await createVirtualChannel(client, await createPanelProject(client)),
      ];
      await openFolders(channels);
      const option = await findOption("folder", folder.name);
      expect(await within(option).findByText("Global")).toBeVisible();
    });

    it("should leave the channels of the Core in place", async () => {
      const [builtin] = await client.channels.retrieve({ builtin: true, limit: 1 });
      assertDefined(builtin);
      await renderResourceMenu(
        <Channel.ContextMenu keys={[builtin.key]} editMenuItems="Edit items" />,
        { client },
      );
      expect(await screen.findByText("Edit items")).toBeTruthy();
      expect(screen.queryByText("Move to folder")).toBeNull();
    });
  });

  describe("Move to Global and to the open project", () => {
    const projectsOf = async (channels: channel.Channel[]) =>
      (await client.channels.retrieve(channels.map(({ key }) => key))).map(
        ({ project: key }) => key,
      );

    const renderMenu = async (channels: channel.Channel[]) =>
      await renderResourceMenu(
        <Channel.ContextMenu keys={channels.map(({ key }) => key)} />,
        { client },
      );

    it("should move every channel out of its project to Global", async () => {
      const projectKey = await createPanelProject(client);
      const channels = [
        await createVirtualChannel(client, projectKey),
        await createVirtualChannel(client, projectKey),
      ];
      await renderMenu(channels);
      fireEvent.click(await screen.findByText("Move to Global"));
      await waitFor(async () =>
        expect(await projectsOf(channels)).toEqual([undefined, undefined]),
      );
    });

    it("should move every global channel to the open project", async () => {
      const channels = [
        await createVirtualChannel(client),
        await createVirtualChannel(client),
      ];
      const { store } = await renderMenu(channels);
      const open = await selectTestProject(store, client);
      const { name } = await client.projects.retrieve(open);
      fireEvent.click(await screen.findByText(`Move to ${name}`));
      await waitFor(async () =>
        expect(await projectsOf(channels)).toEqual([open, open]),
      );
    });

    it("should leave the move out for channels of a project and of Global", async () => {
      const { store } = await renderMenu([
        await createVirtualChannel(client),
        await createVirtualChannel(client, await createPanelProject(client)),
      ]);
      const open = await selectTestProject(store, client);
      const { name } = await client.projects.retrieve(open);
      // The same permission shows both items.
      await screen.findByText("Move to folder");
      expect(screen.queryByText("Move to Global")).toBeNull();
      expect(screen.queryByText(`Move to ${name}`)).toBeNull();
    });
  });

  describe("Plot", () => {
    const createStored = async (projectKey: project.Key): Promise<channel.Channel> =>
      await client.channels.create({
        name: uniqueName("stored"),
        dataType: DataType.FLOAT64,
        project: projectKey,
      });

    const resolvePlot = async (
      store: Awaited<ReturnType<typeof renderResourceMenu>>["store"],
    ): Promise<lineplot.LinePlot> => {
      const tab = await resolveFocusedTab(
        store,
        client,
        (t) =>
          t.variant === "resource" &&
          t.resource.type === lineplot.TYPE_RESOURCE_ID.type,
      );
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      return await client.linePlots.retrieve({ key: tab.resource.key });
    };

    it("should plot the channels that a plot can draw, and leave out the rest", async () => {
      const [a, b, index] = await Promise.all([
        newStoredChannel(client),
        newStoredChannel(client),
        createChannel(),
      ]);
      const { store } = await renderResourceMenu(
        <Channel.ContextMenu keys={[a.key, b.key, index.key]} />,
        { client },
      );
      await selectTestProject(store, client);
      fireEvent.click(await screen.findByText("Plot"));
      const { channels } = await resolvePlot(store);
      expect([...channels.y1].sort()).toEqual([a.key, b.key].sort());
    });

    it("should add the channels to a plot in the panel, then check it", async () => {
      const [shown, added] = await Promise.all([
        newStoredChannel(client),
        newStoredChannel(client),
      ]);
      const Menus = () => {
        const [keys, setKeys] = useState([shown.key]);
        return (
          <>
            <button onClick={() => setKeys([shown.key, added.key])}>Select both</button>
            <Channel.ContextMenu keys={keys} />
          </>
        );
      };
      const { store } = await renderResourceMenu(<Menus />, { client });
      await selectTestProject(store, client);
      fireEvent.click(await screen.findByText("Plot"));
      const plot = await resolvePlot(store);
      expect(plot.channels.y1).toEqual([shown.key]);
      fireEvent.click(screen.getByText("Select both"));
      await screen.findByText("Add to plot");
      const plots = await openSubmenu("Add to plot");
      const item = await within(plots).findByRole("menuitem", { name: plot.name });
      expect(isPlutoDisabled(item)).toBe(false);
      fireEvent.click(item);
      await waitFor(async () => {
        const { channels } = await client.linePlots.retrieve({ key: plot.key });
        expect(channels.y1).toEqual([shown.key, added.key]);
      });
      await waitFor(() => expect(isPlutoDisabled(item)).toBe(true));
    });

    it("should plot global channels and those of one project in that project", async () => {
      const projectKey = await createPanelProject(client);
      const channels = await Promise.all([
        newStoredChannel(client),
        createStored(projectKey),
      ]);
      const keys = channels.map(({ key }) => key);
      const { store } = await renderResourceMenu(<Channel.ContextMenu keys={keys} />, {
        client,
      });
      await selectTestProject(store, client);
      fireEvent.click(await screen.findByText("Plot"));
      await waitFor(async () => {
        const [plot] = await client.linePlots.retrieve({
          where: { projects: [projectKey] },
        });
        assertDefined(plot);
        expect(plot.channels.y1).toEqual(keys);
      });
    });

    it("should disable Plot for channels of several projects", async () => {
      const channels = await Promise.all([
        createStored(await createPanelProject(client)),
        createStored(await createPanelProject(client)),
      ]);
      await renderResourceMenu(
        <Channel.ContextMenu keys={channels.map(({ key }) => key)} />,
        { client },
      );
      const item = await screen.findByRole("menuitem", { name: "Plot" });
      expect(isPlutoDisabled(item)).toBe(true);
    });

    it("should not add a channel of another project to a plot in the panel", async () => {
      const [shown, other] = await Promise.all([
        newStoredChannel(client),
        createStored(await createPanelProject(client)),
      ]);
      const { store } = await renderResourceMenu(
        <>
          <Channel.ContextMenu keys={[shown.key]} />
          <Channel.ContextMenu keys={[other.key]} />
        </>,
        { client },
      );
      await selectTestProject(store, client);
      const [plot] = await waitFor(() => {
        const items = screen.getAllByText("Plot");
        expect(items).toHaveLength(2);
        return items;
      });
      fireEvent.click(plot);
      await resolvePlot(store);
      expect(await screen.findAllByText("Add to plot")).toHaveLength(1);
    });

    it("should disable a plot in the panel that the channels would overfill", async () => {
      const shown = await client.channels.create(
        Array.from({ length: 100 }, () => ({
          name: uniqueName("shown"),
          dataType: DataType.FLOAT64,
        })),
      );
      const added = await newStoredChannel(client);
      const Menus = () => {
        const [keys, setKeys] = useState(shown.map(({ key }) => key));
        return (
          <>
            <button onClick={() => setKeys([shown[0].key, added.key])}>Change</button>
            <Channel.ContextMenu keys={keys} />
          </>
        );
      };
      const { store } = await renderResourceMenu(<Menus />, { client });
      await selectTestProject(store, client);
      fireEvent.click(await screen.findByText("Plot"));
      const plot = await resolvePlot(store);
      expect(plot.channels.y1).toHaveLength(100);
      fireEvent.click(screen.getByText("Change"));
      await screen.findByText("Add to plot");
      const plots = await openSubmenu("Add to plot");
      const item = await within(plots).findByRole("menuitem", { name: plot.name });
      await waitFor(() => expect(isPlutoDisabled(item)).toBe(true));
    });

    it("should disable Plot for more channels than one plot can show", async () => {
      const channels = await client.channels.create(
        Array.from({ length: 101 }, () => ({
          name: uniqueName("many"),
          dataType: DataType.FLOAT64,
        })),
      );
      await renderResourceMenu(
        <Channel.ContextMenu keys={channels.map(({ key }) => key)} />,
        { client },
      );
      const item = await screen.findByRole("menuitem", { name: "Plot" });
      expect(isPlutoDisabled(item)).toBe(true);
    });
  });

  describe("Copy", () => {
    it("should copy the paths and the code of every channel, in the order of the keys", async () => {
      const writeText = stubClipboardWriteText();
      const folder = await createChannelGroup(client);
      const channels = await Promise.all([
        createVirtualChannel(client),
        createVirtualChannel(client),
      ]);
      const keys = channels.map(({ key }) => key);
      await client.channels.setGroup(keys, folder.key);
      // The Core answers in the order of the keys as numbers.
      channels.sort((a, b) => b.key - a.key);
      const [a, b] = channels.map(({ name }) => `${folder.name}.${name}`);
      const shown = channels.map(({ key }) => key);
      await renderResourceMenu(<Channel.ContextMenu keys={shown} />, { client });
      await screen.findByText("Copy");
      const copy = await openSubmenu("Copy");
      fireEvent.click(within(copy).getByText("Paths"));
      await waitFor(() => expect(writeText).toHaveBeenLastCalledWith(`${a}\n${b}`));
      fireEvent.click(within(copy).getByText("Python code"));
      await waitFor(() =>
        expect(writeText).toHaveBeenLastCalledWith(
          `channels = client.channels.retrieve([\n    "${a}",\n    "${b}",\n])`,
        ),
      );
      expect(within(copy).queryByText("Link")).toBeNull();
    });

    it("should name the project of a channel in the code", async () => {
      const writeText = stubClipboardWriteText();
      const projectKey = await createPanelProject(client);
      const { name: holder } = await client.projects.retrieve(projectKey);
      const ch = await createVirtualChannel(client, projectKey);
      await renderResourceMenu(<Channel.ContextMenu keys={[ch.key]} />, { client });
      await screen.findByText("Copy");
      const copy = await openSubmenu("Copy");
      await waitFor(() => {
        fireEvent.click(within(copy).getByText("Python code"));
        expect(writeText).toHaveBeenLastCalledWith(
          `ch = client.channels.retrieve("${ch.name}", project="${holder}")`,
        );
      });
      fireEvent.click(within(copy).getByText("TypeScript code"));
      await waitFor(() =>
        expect(writeText).toHaveBeenLastCalledWith(
          `const ch = await client.channels.retrieve("${ch.name}", { project: "${holder}" });`,
        ),
      );
    });

    it("should leave the path and the code out when the user cannot retrieve the folder", async () => {
      const folder = await createChannelGroup(client);
      const ch = await createVirtualChannel(client);
      await client.channels.setGroup([ch.key], folder.key);
      const subject = await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID],
      });
      await renderResourceMenu(<Channel.ContextMenu keys={[ch.key]} />, {
        client: subject,
      });
      await screen.findByText("Copy");
      const copy = await openSubmenu("Copy");
      expect(await within(copy).findByText("Name")).toBeTruthy();
      expect(within(copy).queryByText("Path")).toBeNull();
      expect(within(copy).queryByText("Python code")).toBeNull();
      expect(within(copy).queryByText("TypeScript code")).toBeNull();
    });

    it("should leave the code out for channels of several projects", async () => {
      const [a, b] = await Promise.all([
        createVirtualChannel(client),
        createVirtualChannel(client, await createPanelProject(client)),
      ]);
      await renderResourceMenu(<Channel.ContextMenu keys={[a.key, b.key]} />, {
        client,
      });
      await screen.findByText("Copy");
      const copy = await openSubmenu("Copy");
      expect(await within(copy).findByText("Paths")).toBeTruthy();
      expect(within(copy).queryByText("Python code")).toBeNull();
      expect(within(copy).queryByText("TypeScript code")).toBeNull();
    });
  });

  describe.each(["Download data", "Retention rule", "Delete data"])("%s", (item) => {
    it("should be there for the channels that hold samples", async () => {
      const [stored, live] = await Promise.all([
        newStoredChannel(client),
        createVirtualChannel(client),
      ]);
      await renderResourceMenu(
        <>
          <Channel.ContextMenu keys={[stored.key]} />
          <Channel.ContextMenu keys={[live.key]} />
        </>,
        { client },
      );
      await waitFor(() => expect(screen.getAllByText("Copy")).toHaveLength(2));
      expect(screen.getAllByText(item)).toHaveLength(1);
    });
  });

  describe("Download data", () => {
    it("should open the dialog on the channels that a file can hold", async () => {
      const [a, b, video, live] = await Promise.all([
        newStoredChannel(client),
        newStoredChannel(client),
        newStoredChannel(client, DataType.VIDEO),
        createVirtualChannel(client),
      ]);
      await renderResourceMenu(
        <Channel.ContextMenu keys={[a.key, video.key, live.key, b.key]} />,
        { client },
      );
      fireEvent.click(await screen.findByText("Download data"));
      await findDownloadDialog();
      expect(await screen.findByText("2 selected")).toBeTruthy();
    });

    it("should give the surface the channels that a file can hold", async () => {
      const [stored, live] = await Promise.all([
        newStoredChannel(client),
        createVirtualChannel(client),
      ]);
      const onDownload = vi.fn();
      await renderResourceMenu(
        <Channel.ContextMenu keys={[stored.key, live.key]} onDownload={onDownload} />,
        { client },
      );
      fireEvent.click(await screen.findByText("Download data"));
      expect(onDownload).toHaveBeenCalledExactlyOnceWith({
        channels: [stored.key],
        name: stored.name,
      });
    });
  });

  describe("Retention rule", () => {
    it("should open the rule of the channel", async () => {
      const ch = await newStoredChannel(client);
      await renderResourceMenu(<Channel.ContextMenu keys={[ch.key]} />, { client });
      fireEvent.click(await screen.findByText("Retention rule"));
      expect(await screen.findByText("Applies to 1 channel.")).toBeTruthy();
    });

    it("should leave the item out for a user who cannot see the rules", async () => {
      const ch = await newStoredChannel(client);
      const subject = await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID],
        delete: [channel.TYPE_RESOURCE_ID],
      });
      await renderResourceMenu(<Channel.ContextMenu keys={[ch.key]} />, {
        client: subject,
      });
      expect(await screen.findByText("Delete")).toBeTruthy();
      expect(screen.queryByText("Retention rule")).toBeNull();
    });
  });

  describe("Delete data", () => {
    it("should open the dialog on the channels that hold samples", async () => {
      const [a, b, live] = await Promise.all([
        newStoredChannel(client),
        newStoredChannel(client),
        createVirtualChannel(client),
      ]);
      await renderResourceMenu(
        <Channel.ContextMenu keys={[a.key, live.key, b.key]} />,
        { client },
      );
      fireEvent.click(await screen.findByText("Delete data"));
      expect(await screen.findByText("2 selected")).toBeTruthy();
    });

    it("should leave the item out for a user who may only delete channels", async () => {
      const ch = await newStoredChannel(client);
      const grants = {
        retrieve: [channel.TYPE_RESOURCE_ID],
        delete: [channel.TYPE_RESOURCE_ID],
      };
      const subject = await createTestClientWithGrants(client, grants);
      await renderResourceMenu(<Channel.ContextMenu keys={[ch.key]} />, {
        client: subject,
      });
      expect(await screen.findByText("Delete")).toBeTruthy();
      expect(screen.queryByText("Delete data")).toBeNull();
    });
  });

  describe("Open", () => {
    it("should open the page of the channel", async () => {
      const ch = await createChannel();
      const { store } = await renderResourceMenu(
        <Channel.ContextMenu keys={[ch.key]} />,
        { client },
      );
      await selectTestProject(store, client);
      fireEvent.click(await screen.findByText("Open"));
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource).toEqual(channel.resourceID(ch.key));
    });

    it("should open the page of a channel of another project in that project", async () => {
      const project = await createPanelProject(client);
      const ch = await createVirtualChannel(client, project);
      const { store } = await renderResourceMenu(
        <Channel.ContextMenu keys={[ch.key]} />,
        { client },
      );
      await selectTestProject(store, client);
      fireEvent.click(await screen.findByText("Open"));
      expect(await resolvePendingOpen(store)).toEqual({
        project,
        resource: channel.resourceID(ch.key),
      });
    });

    it("should leave Open out for two channels", async () => {
      const [a, b] = await Promise.all([createChannel(), createChannel()]);
      const { store } = await renderResourceMenu(
        <>
          <Channel.ContextMenu keys={[a.key, b.key]} />
          <Channel.ContextMenu keys={[a.key]} />
        </>,
        { client },
      );
      await selectTestProject(store, client);
      // The menu of one channel proves that the user may open tabs.
      expect(await screen.findAllByText("Open")).toHaveLength(1);
    });

    it("should leave Open out for a user who may not open tabs", async () => {
      const ch = await createChannel();
      const subject = await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID],
        delete: [channel.resourceID(ch.key)],
      });
      const TabGrant = () => `Can open a tab: ${Panel.useCanOpenTab()}`;
      await renderResourceMenu(
        <>
          <Channel.ContextMenu keys={[ch.key]} />
          <TabGrant />
        </>,
        { client: subject },
      );
      // Delete and Open wait for separate grants, so the spec waits for both answers.
      expect(await screen.findByText("Can open a tab: false")).toBeTruthy();
      expect(await screen.findByText("Delete")).toBeTruthy();
      expect(screen.queryByText("Open")).toBeNull();
    });
  });

  describe("replaced items", () => {
    it("should offer Edit calculation for a calculated channel", async () => {
      const ch = await createTestCalculatedChannel(client);
      await renderResourceMenu(<Channel.ContextMenu keys={[ch.key]} />, { client });
      expect(await screen.findByText("Edit calculation")).toBeTruthy();
    });

    it("should leave out Edit calculation when the surface replaces it", async () => {
      const ch = await createTestCalculatedChannel(client);
      await renderResourceMenu(
        <Channel.ContextMenu
          keys={[ch.key]}
          onRename={() => {}}
          replacedItems={["openCalculated"]}
        />,
        { client },
      );
      // Rename needs the same grant as Edit calculation.
      expect(await screen.findByText("Rename")).toBeTruthy();
      expect(screen.queryByText("Edit calculation")).toBeNull();
    });

    describe("in the search palette", () => {
      const renderSearchMenu = async (ch: channel.Channel) => {
        const { ContextMenu } = Channel.SEARCH_LIST_ITEMS.channel ?? {};
        if (ContextMenu == null) throw new Error("channels have no search menu");
        const item = createResource(channel.resourceID(ch.key), ch.name);
        return await renderResourceMenu(
          <>
            <ContextMenu item={item} />
            <section aria-label="Tree menu">
              <Channel.ContextMenu keys={[ch.key]} />
            </section>
          </>,
          { client },
        );
      };

      it("should offer Open once when Enter opens the page", async () => {
        await renderSearchMenu(await newStoredChannel(client));
        // The tree's menu shows Open once the user may open tabs.
        const tree = screen.getByRole("region", { name: "Tree menu" });
        expect(await within(tree).findByText("Open")).toBeTruthy();
        expect(screen.getAllByText("Open")).toHaveLength(2);
      });

      it("should still offer Open when Enter adds the channel to a plot", async () => {
        const { store } = await renderSearchMenu(await newStoredChannel(client));
        const { key, project } = await client.linePlots.create({
          project: await createPanelProject(client),
          name: uniqueName("plot"),
        });
        await act(async () => {
          await focusResource(client, store, lineplot.resourceID(key), project);
        });
        // Both menus have an Add to plot submenu, and Enter adds one more.
        await waitFor(() => expect(screen.getAllByText("Add to plot")).toHaveLength(3));
        expect(screen.getAllByText("Open")).toHaveLength(2);
      });
    });

    it("should leave out Edit calculation when the user cannot retrieve it", async () => {
      const ch = await createTestCalculatedChannel(client);
      const user = await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID],
        update: [channel.TYPE_RESOURCE_ID],
      });
      await renderResourceMenu(
        <Channel.ContextMenu keys={[ch.key]} onRename={() => {}} />,
        { client: user },
      );
      expect(await screen.findByText("Rename")).toBeTruthy();
      expect(screen.queryByText("Edit calculation")).toBeNull();
    });
  });
});
