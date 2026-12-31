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
  channel,
  DataType,
  group,
  impact,
  NotFoundError,
  rack,
  resource,
  type Synnax,
  type table,
} from "@synnaxlabs/client";
import {
  createTestClient,
  failRequests,
  holdChanges,
  RoleClients,
} from "@synnaxlabs/client/testutil";
import { Unreachable } from "@synnaxlabs/freighter";
import type { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Channel } from "@/feature/channel";
import { Group } from "@/feature/group";
import { Rack } from "@/feature/rack";
import { Device } from "@/platform/device";
import {
  findLastButton,
  findLastEnabledButton,
  findModalWithText,
  isModalDrawn,
  pressEscape,
} from "@/platform/modals/testutil";
import { Tree } from "@/platform/tree";
import {
  createResource,
  expandTreeRow,
  findTreeRootDrop,
  findTreeRow,
  getTreeRow,
  openTreeRowContextMenu,
  renderLiveTree,
  renderTreeContextMenu,
  retrieveChildGroupKeys,
} from "@/platform/tree/testutil";
import { awaitTextEditingElement, commitTextEdit, dragOnto } from "@/testutil";

const client = createTestClient();

const ChannelFolder = Group.createTreeItems([Channel.GROUP_MEMBER]).group;
const DeviceGroup = Group.createTreeItems([Rack.GROUP_MEMBER]).group;

const createFolder = async (parent?: group.Group): Promise<group.Group> =>
  await client.groups.create({
    ...(parent == null
      ? { scope: "channel" }
      : { parent: group.resourceID(parent.key) }),
    name: uniqueName("folder"),
  });

const createChannel = async (
  folder: group.Group,
  name: string = uniqueName("ch"),
): Promise<channel.Channel> =>
  await client.channels.create({
    name,
    dataType: DataType.FLOAT32,
    virtual: true,
    group: folder.key,
  });

/**
 * Creates a channel in folder that count tables show, then deletes it. The tables keep
 * their links, so the Core keeps the deleted channel at its path.
 */
const createDeleted = async (
  folder: group.Group,
  name: string = uniqueName("ch"),
  count: number = 1,
): Promise<{
  deleted: channel.Channel;
  holder: table.Table;
  holders: table.Table[];
}> => {
  const deleted = await createChannel(folder, name);
  const proj = await client.projects.create({ name: uniqueName("proj") });
  const holders: table.Table[] = [];
  for (let i = 0; i < count; i++)
    holders.push(
      await client.tables.create({
        project: proj.key,
        name: uniqueName("table"),
        columns: [{ key: "a" }],
        rows: [
          {
            key: "r",
            cells: [{ key: "a", config: { variant: "readout", channel: deleted.key } }],
          },
        ],
      }),
    );
  const change = impact.deleteChannels([deleted.key]);
  const { token } = await client.impact.plan(change);
  await client.impact.apply(change, { token });
  return { deleted, holder: holders[0], holders };
};

/** Returns the channel that the cell of holder shows. */
const shownBy = async (
  holder: table.Table,
  reader = client,
): Promise<channel.Key | undefined> => {
  const { rows } = await reader.tables.retrieve(holder.key);
  const config = rows[0]?.cells[0]?.config;
  return config?.variant === "readout" ? config.channel : undefined;
};

const folderResource = (g: group.Group) =>
  createResource(group.resourceID(g.key), g.name);

const nodeKey = (g: group.Group) => resource.idToString(group.resourceID(g.key));

/**
 * Opens the menu of folder, under parent, and presses the menu item named verb. An open
 * folder that shows no child offers Delete, and any other offers Delete folder only.
 * @returns the time of the press. Every clock of the dialog starts after it.
 */
const pressInMenu = async (
  verb: "Delete" | "Delete folder only",
  folder: group.Group,
  parent: group.Group,
): Promise<number> => {
  const nodes: PTree.Node<string>[] = [
    {
      key: nodeKey(parent),
      children: [
        { key: nodeKey(folder), children: verb === "Delete" ? [] : undefined },
      ],
    },
  ];
  const expanded =
    verb === "Delete" ? [nodeKey(parent), nodeKey(folder)] : [nodeKey(parent)];
  assertDefined(ChannelFolder.ContextMenu);
  await renderTreeContextMenu(ChannelFolder.ContextMenu, {
    client,
    resources: [folderResource(parent), folderResource(folder)],
    selected: [group.resourceID(folder.key)],
    parentID: group.resourceID(parent.key),
    stateOverrides: { nodes, expanded },
  });
  const item = await screen.findByText(verb);
  const pressed = performance.now();
  fireEvent.click(item);
  return pressed;
};

const findGroupOf = async (title: string): Promise<HTMLElement> =>
  await screen.findByRole("region", { name: title });

const expectFolderGone = async (folder: group.Group): Promise<void> =>
  await waitFor(async () => {
    await expect(client.groups.retrieve({ key: folder.key })).rejects.toSatisfy((e) =>
      NotFoundError.matches(e),
    );
  });

const pathOf = (...names: string[]): string => names.join(".");

interface HeldPlan {
  /** Lets the held plan go on to the Core. */
  answer: () => void;
  /** Resolves once the held plan has answered. */
  planned: Promise<void>;
  /** How many applies the dialog sent. */
  applies: () => number;
}

/** Holds the next plan until answer, and counts every apply. */
const holdPlan = (): HeldPlan => {
  const plan = client.impact.plan.bind(client.impact);
  let answer = () => {};
  const answered = new Promise<void>((resolve) => {
    answer = resolve;
  });
  let settle = () => {};
  const planned = new Promise<void>((resolve) => {
    settle = resolve;
  });
  const planSpy = vi
    .spyOn(client.impact, "plan")
    .mockImplementationOnce(async (...args) => {
      await answered;
      const result = plan(...args);
      void result.then(settle, settle);
      return await result;
    });
  const apply = vi.spyOn(client.impact, "apply");
  onTestFinished(() => {
    planSpy.mockRestore();
    apply.mockRestore();
  });
  return { answer: () => answer(), planned, applies: () => apply.mock.calls.length };
};

/** How long the dialog waits for its plan before it shows a spinner. */
const SPINNER_DELAY_MS = 150;

/** The shortest time that the dialog shows a spinner. */
const SPINNER_MIN_MS = 300;

/** The clock error that a time check allows: the spinner counts whole milliseconds. */
const CLOCK_SLACK_MS = 10;

/** The class of a button that warns, as the delete of a channel does. */
const WARNS = "lyra--status-error";

const CHANNEL_ITEMS = { ...Channel.TREE_ITEMS, group: ChannelFolder };

/** Renders the channel tree with top as its one top folder, and opens top. */
const renderChannelTree = async (
  top: group.Group,
  as: Synnax = client,
): Promise<void> => {
  await renderLiveTree({
    client: as,
    projectClient: client,
    root: channel.TYPE_RESOURCE_ID,
    items: CHANNEL_ITEMS,
    rootItems: { channel: ChannelFolder },
    listRoot: (c) => [
      Tree.createSource(
        c.groups,
        { where: { key: { in: [top.key] } } },
        Tree.toResource("group"),
      ),
    ],
  });
  await findTreeRow(top.name);
  expandTreeRow(top.name);
};

/** Opens the tree row named from, and waits for the row named child inside it. */
const openRow = async (from: string, child: string): Promise<void> => {
  await findTreeRow(from);
  expandTreeRow(from);
  await findTreeRow(child);
};

const programText = (path: string): string => `func a() f64 {\n    return ${path}\n}`;

/** Creates a program whose text is raw. */
const createProgramFrom = async (raw: string): Promise<arc.Arc> =>
  await client.arcs.create({
    name: uniqueName("program"),
    type: "automation",
    source: { mode: "text", text: { raw } },
  });

/** Creates a program whose text names the channel at path. */
const createProgram = async (path: string): Promise<arc.Arc> =>
  await createProgramFrom(programText(path));

const textOf = async (program: arc.Arc, reader = client): Promise<string> => {
  const { source } = await reader.arcs.retrieve(program.key);
  if (source.mode !== "text") throw new Error("expected a program written as text");
  return source.text.raw;
};

/** Renames the tree row named from to to, in the tree. */
const renameRow = async (from: string, to: string): Promise<void> => {
  await openTreeRowContextMenu(from);
  fireEvent.click(await screen.findByText("Rename"));
  commitTextEdit(await awaitTextEditingElement(), to);
};

const nameOf = async (g: group.Group): Promise<string> =>
  (await client.groups.retrieve({ key: g.key })).name;

/** The note of a dialog whose plan the Core refused as stale. */
const CHANGED = "These records changed. Check them again.";

/** Renames folder to name as another viewer does, through its own plan. */
const renameElsewhere = async (folder: group.Group, name: string): Promise<void> => {
  const change = impact.renameGroup(folder.key, name);
  const { token } = await client.impact.plan(change);
  await client.impact.apply(change, { token });
};

const channelKeysIn = async (g: group.Group): Promise<channel.Key[]> =>
  (await client.channels.retrieve({ where: { groups: [g.key] } })).map(
    ({ key }) => key,
  );

/** Waits for the dialog that asks the user, with its title. */
const findDialog = async (title: string): Promise<HTMLElement> => {
  const dialog = await screen.findByRole("dialog");
  await within(dialog).findByText(title);
  return dialog;
};

describe("folder impact dialog", () => {
  describe("delete", () => {
    it("should delete a folder that holds nothing with no dialog", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      await pressInMenu("Delete", folder, parent);
      await expectFolderGone(folder);
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    });

    it("should draw no backdrop while a folder that holds nothing deletes", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      // Only the frames before the spinner delay count: a slow plan shows a spinner.
      const start = await pressInMenu("Delete", folder, parent);
      const drawn: number[] = [];
      let frames = 0;
      while (document.querySelector("dialog") != null) {
        frames++;
        const at = performance.now() - start;
        if (at < SPINNER_DELAY_MS && isModalDrawn()) drawn.push(at);
        await new Promise((resolve) => requestAnimationFrame(resolve));
      }
      expect(frames).toBeGreaterThan(0);
      expect(drawn).toEqual([]);
      await expectFolderGone(folder);
    });

    it("should keep a dialog that a slow empty delete showed until its spinner ends", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      // The Core applies the delete, but its answer waits until the dialog shows.
      const apply = client.impact.apply.bind(client.impact);
      let answer = () => {};
      const answered = new Promise<void>((resolve) => {
        answer = resolve;
      });
      const spy = vi
        .spyOn(client.impact, "apply")
        .mockImplementationOnce(async (...args) => {
          const applied = await apply(...args);
          await answered;
          return applied;
        });
      onTestFinished(() => spy.mockRestore());
      const pressed = await pressInMenu("Delete", folder, parent);
      await waitFor(() => expect(isModalDrawn()).toBe(true));
      await act(async () => answer());
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      // A spinner shows SPINNER_DELAY_MS or more after the press and stays at least
      // SPINNER_MIN_MS, so the dialog cannot close sooner, however late the answer is.
      // A slow first plan can show the plan's spinner before the apply starts.
      expect(performance.now() - pressed).toBeGreaterThanOrEqual(
        SPINNER_DELAY_MS + SPINNER_MIN_MS - CLOCK_SLACK_MS,
      );
      await expectFolderGone(folder);
    });

    it("should keep a dialog that a slow empty plan showed until its spinner ends", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      const held = holdPlan();
      const start = await pressInMenu("Delete", folder, parent);
      await waitFor(() => expect(isModalDrawn()).toBe(true));
      held.answer();
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      // The spinner shows SPINNER_DELAY_MS after the plan starts and stays at least
      // SPINNER_MIN_MS, so a fast apply of the empty plan cannot close the dialog
      // sooner.
      expect(performance.now() - start).toBeGreaterThanOrEqual(
        SPINNER_DELAY_MS + SPINNER_MIN_MS - CLOCK_SLACK_MS,
      );
      expect(held.applies()).toBe(1);
      await expectFolderGone(folder);
    });

    it("should wait for a press when a retry after a failed first plan touches nothing", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      const plan = vi
        .spyOn(client.impact, "plan")
        .mockRejectedValueOnce(new Error("plan failed"));
      const apply = vi.spyOn(client.impact, "apply");
      onTestFinished(() => {
        plan.mockRestore();
        apply.mockRestore();
      });
      await pressInMenu("Delete", folder, parent);
      fireEvent.click(await screen.findByRole("button", { name: "Try again" }));
      const remove = await findLastEnabledButton("Delete");
      expect(apply).not.toHaveBeenCalled();
      expect((await client.groups.retrieve({ key: folder.key })).key).toBe(folder.key);
      fireEvent.click(remove);
      await expectFolderGone(folder);
    });

    it("should list each deleted channel of the folder by its path", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      const { deleted } = await createDeleted(folder);
      await pressInMenu("Delete", folder, parent);
      const dialog = await screen.findByRole("dialog");
      expect(within(dialog).getByText(`Delete folder ${folder.name}`)).toBeTruthy();
      const list = await findGroupOf("Older deleted channel");
      expect(list.textContent).toContain(
        pathOf(parent.name, folder.name, deleted.name),
      );
      const remove = await findLastEnabledButton("Delete");
      expect(remove.className).toContain(WARNS);
      fireEvent.click(remove);
      await expectFolderGone(folder);
    });

    it("should title the group in the plural for more than one deleted channel", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      const first = await createDeleted(folder);
      const second = await createDeleted(folder);
      await pressInMenu("Delete", folder, parent);
      const list = await findGroupOf("Older deleted channels");
      expect(list.textContent).toContain(first.deleted.name);
      expect(list.textContent).toContain(second.deleted.name);
    });

    it("should keep the folder when the user cancels", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      await createDeleted(folder);
      await pressInMenu("Delete", folder, parent);
      await findGroupOf("Older deleted channel");
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect((await client.groups.retrieve({ key: folder.key })).name).toBe(
        folder.name,
      );
    });

    it("should show why the delete failed when the folder still holds a channel", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      // The tree shows the folder open and empty, but the Core holds a channel in it.
      await createChannel(folder);
      await pressInMenu("Delete", folder, parent);
      await findModalWithText("Failed to delete folder");
      expect((await client.groups.retrieve({ key: folder.key })).name).toBe(
        folder.name,
      );
    });
  });

  describe("pending", () => {
    const cancelsCleanly = async (cancel: () => Promise<void>): Promise<void> => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      const held = holdPlan();
      await pressInMenu("Delete", folder, parent);
      expect(isModalDrawn()).toBe(false);
      await cancel();
      await waitFor(() => expect(document.querySelector("dialog")).toBeNull());
      held.answer();
      await act(async () => await held.planned);
      expect(document.querySelector("dialog")).toBeNull();
      expect(held.applies()).toBe(0);
      expect((await client.groups.retrieve({ key: folder.key })).key).toBe(folder.key);
    };

    it("should cancel the delete on Escape before its plan arrives", async () => {
      await cancelsCleanly(pressEscape);
    });

    it("should delete once its plan arrives after a click on the page", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      const held = holdPlan();
      await pressInMenu("Delete", folder, parent);
      expect(isModalDrawn()).toBe(false);
      // In WebKit a real click can outlast the pending limit, so the modal draws first
      // and the click lands on its surface. This press goes out in the same tick as the
      // check that the modal is still pending.
      fireEvent.pointerDown(document.body);
      expect(document.querySelector("dialog")).not.toBeNull();
      held.answer();
      await expectFolderGone(folder);
      expect(held.applies()).toBe(1);
    });
  });

  describe("ungroup", () => {
    it("should move a deleted channel to the parent, so a new channel there reconnects its table", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      await createChannel(folder);
      const { deleted, holder } = await createDeleted(folder);
      await pressInMenu("Delete folder only", folder, parent);
      await expectFolderGone(folder);
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      const created = await createChannel(parent, deleted.name);
      await waitFor(async () => expect(await shownBy(holder)).toBe(created.key));
    });

    it("should list a deleted channel that cannot move because the parent has its name", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      const name = uniqueName("ch");
      const { deleted, holder } = await createDeleted(folder, name);
      await createChannel(parent, name);
      await pressInMenu("Delete folder only", folder, parent);
      const dialog = await screen.findByRole("dialog");
      expect(within(dialog).getByText(`Delete folder ${folder.name}`)).toBeTruthy();
      const list = await findGroupOf("Older deleted channel that cannot move");
      expect(list.textContent).toContain(pathOf(parent.name, folder.name, name));
      const ungroup = await findLastEnabledButton("Delete");
      expect(ungroup.className).not.toContain(WARNS);
      fireEvent.click(ungroup);
      await expectFolderGone(folder);
      expect(await shownBy(holder, createTestClient())).toBe(deleted.key);
    });

    it("should list and edit a program that names a channel of the group", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      const ch = await createChannel(folder);
      const program = await createProgram(pathOf(parent.name, folder.name, ch.name));
      await pressInMenu("Delete folder only", folder, parent);
      await findDialog(`Delete folder ${folder.name}`);
      const edited = await findGroupOf("Text edited to the new paths");
      await within(edited).findByText(program.name);
      fireEvent.click(await findLastEnabledButton("Delete"));
      await expectFolderGone(folder);
      await waitFor(async () =>
        expect(await textOf(program)).toBe(programText(pathOf(parent.name, ch.name))),
      );
    });

    it("should refuse a member whose name the parent holds before it lists a program to edit", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      const ch = await createChannel(folder);
      await createChannel(parent, ch.name);
      const program = await createProgram(pathOf(parent.name, folder.name, ch.name));
      await pressInMenu("Delete folder only", folder, parent);
      await screen.findByText(
        `A channel named ${ch.name} already exists in the same folder`,
      );
      expect(screen.queryByText(program.name)).toBeNull();
      expect(await channelKeysIn(folder)).toEqual([ch.key]);
    });

    it("should list the records that show a moved channel in place of a deleted one", async () => {
      const parent = await createFolder();
      const folder = await createFolder(parent);
      const name = uniqueName("ch");
      const { holder } = await createDeleted(parent, name);
      const moved = await createChannel(folder, name);
      await pressInMenu("Delete folder only", folder, parent);
      const shows = await findGroupOf("Reconnects to a moved channel");
      await within(shows).findByText(holder.name);
      const replaced = await findGroupOf(
        "Older deleted channel replaced by a moved channel",
      );
      expect(replaced.textContent).toContain(pathOf(parent.name, name));
      fireEvent.click(await findLastEnabledButton("Delete"));
      await expectFolderGone(folder);
      await waitFor(async () => expect(await shownBy(holder)).toBe(moved.key));
    });
  });

  describe("rename", () => {
    it("should rename a folder that no text names with no dialog", async () => {
      const top = await createFolder();
      const folder = await createFolder(top);
      await createChannel(folder);
      await renderChannelTree(top);
      const name = uniqueName("folder");
      await renameRow(folder.name, name);
      await waitFor(async () => expect(await nameOf(folder)).toBe(name));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    });

    it("should refuse a taken name before it lists a program to edit", async () => {
      const top = await createFolder();
      const folder = await createFolder(top);
      const taken = await createFolder(top);
      const ch = await createChannel(folder);
      const program = await createProgram(pathOf(top.name, folder.name, ch.name));
      await renderChannelTree(top);
      await renameRow(folder.name, taken.name);
      await screen.findByText(
        `A folder named ${taken.name} already exists in the same folder`,
      );
      expect(screen.queryByText(program.name)).toBeNull();
      expect(await nameOf(folder)).toBe(folder.name);
    });

    it("should edit a program that names a channel of the folder on Rename", async () => {
      const top = await createFolder();
      const folder = await createFolder(top);
      const ch = await createChannel(folder);
      const program = await createProgram(pathOf(top.name, folder.name, ch.name));
      await renderChannelTree(top);
      const name = uniqueName("folder");
      await renameRow(folder.name, name);
      await findDialog(`Rename folder ${folder.name} to ${name}`);
      const edited = await findGroupOf("Text edited to the new paths");
      await within(edited).findByText(program.name);
      fireEvent.click(await findLastEnabledButton("Rename"));
      await waitFor(async () =>
        expect(await textOf(program)).toBe(
          programText(pathOf(top.name, name, ch.name)),
        ),
      );
      await waitFor(async () => expect(await nameOf(folder)).toBe(name));
    });

    it("should note a rename by another viewer while the dialog asks", async () => {
      const top = await createFolder();
      const folder = await createFolder(top);
      const ch = await createChannel(folder);
      const program = await createProgram(pathOf(top.name, folder.name, ch.name));
      await renderChannelTree(top);
      const name = uniqueName("folder");
      await renameRow(folder.name, name);
      await findLastEnabledButton("Rename");
      const other = uniqueName("folder");
      await renameElsewhere(folder, other);
      fireEvent.click(findLastButton("Rename"));
      await screen.findByText(CHANGED);
      expect(await nameOf(folder)).toBe(other);
      await findDialog(`Rename folder ${other} to ${name}`);
      fireEvent.click(await findLastEnabledButton("Rename"));
      await waitFor(async () => expect(await nameOf(folder)).toBe(name));
      await waitFor(async () =>
        expect(await textOf(program)).toBe(
          programText(pathOf(top.name, name, ch.name)),
        ),
      );
    });

    it("should fail the plan with Try again when the read of the current names cannot reach the Core", async () => {
      const top = await createFolder();
      const folder = await createFolder(top);
      const ch = await createChannel(folder);
      await createProgram(pathOf(top.name, folder.name, ch.name));
      await renderChannelTree(top);
      const name = uniqueName("folder");
      await renameRow(folder.name, name);
      await findLastEnabledButton("Rename");
      await renameElsewhere(folder, uniqueName("folder"));
      failRequests(client, "/group/retrieve", new Unreachable());
      fireEvent.click(findLastButton("Rename"));
      await screen.findByText(CHANGED);
      await screen.findByRole("button", { name: "Try again" });
    });

    it("should name the folder as the Core holds it while the change stream lags", async () => {
      const viewer = createTestClient();
      const changes = holdChanges(viewer);
      const top = await createFolder();
      const folder = await createFolder(top);
      const ch = await createChannel(folder);
      await createProgram(pathOf(top.name, folder.name, ch.name));
      await renderChannelTree(top, viewer);
      // The Console's other views hold the records in the client cache.
      await viewer.resources.retrieve([group.resourceID(folder.key)]);
      const name = uniqueName("folder");
      await renameRow(folder.name, name);
      await findLastEnabledButton("Rename");
      changes.engage();
      const other = uniqueName("folder");
      await renameElsewhere(folder, other);
      fireEvent.click(findLastButton("Rename"));
      await screen.findByText(CHANGED);
      await findDialog(`Rename folder ${other} to ${name}`);
      expect(changes.held()).toBeGreaterThan(0);
      fireEvent.click(await findLastEnabledButton("Rename"));
      await waitFor(async () => expect(await nameOf(folder)).toBe(name));
    });

    it("should show the new name while the dialog asks, and the old one after Cancel", async () => {
      const top = await createFolder();
      const folder = await createFolder(top);
      const ch = await createChannel(folder);
      const program = await createProgram(pathOf(top.name, folder.name, ch.name));
      await renderChannelTree(top);
      const name = uniqueName("folder");
      await renameRow(folder.name, name);
      await findLastEnabledButton("Rename");
      expect(getTreeRow(name)).toBeTruthy();
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() => expect(getTreeRow(folder.name)).toBeTruthy());
      expect(screen.queryByText(name)).toBeNull();
      expect(await nameOf(folder)).toBe(folder.name);
      expect(await textOf(program)).toBe(
        programText(pathOf(top.name, folder.name, ch.name)),
      );
    });

    it("should quote the path of a program when the new folder name has a space", async () => {
      const top = await createFolder();
      const folder = await createFolder(top);
      const ch = await createChannel(folder);
      const program = await createProgram(pathOf(top.name, folder.name, ch.name));
      await renderChannelTree(top);
      const name = `rig ${uniqueName("folder")}`;
      await renameRow(folder.name, name);
      const edits = await findGroupOf("Text edited to the new paths");
      await within(edits).findByText(program.name);
      fireEvent.click(await findLastEnabledButton("Rename"));
      await waitFor(async () => expect(await nameOf(folder)).toBe(name));
      await waitFor(async () =>
        expect(await textOf(program)).toBe(
          programText(`'${pathOf(top.name, name, ch.name)}'`),
        ),
      );
    });

    it("should keep a program whose raw format string cannot hold the new path", async () => {
      const top = await createFolder();
      const folder = await createFolder(top);
      const ch = await createChannel(folder);
      const raw = `func a() str {\n    return rf"{${pathOf(top.name, folder.name, ch.name)}}"\n}`;
      const program = await createProgramFrom(raw);
      await renderChannelTree(top);
      const name = `rig "${uniqueName("folder")}"`;
      await renameRow(folder.name, name);
      const kept = await findGroupOf("Text that cannot be edited");
      await within(kept).findByText(program.name);
      expect(within(kept).getByText("In a raw format string")).toBeTruthy();
      const rename = await findLastEnabledButton("Rename");
      expect(rename.className).not.toContain(WARNS);
      fireEvent.click(rename);
      await waitFor(async () => expect(await nameOf(folder)).toBe(name));
      expect(await textOf(program, createTestClient())).toBe(raw);
    });

    it("should edit a quoted path and keep its quotes", async () => {
      const top = await createFolder();
      const folder = await client.groups.create({
        parent: group.resourceID(top.key),
        name: `rig ${uniqueName("folder")}`,
      });
      const ch = await client.channels.create({
        name: uniqueName("ch"),
        dataType: DataType.FLOAT64,
        virtual: true,
      });
      const program = await createProgram(ch.name);
      await expect
        .poll(async () => (await client.arcs.retrieve(program.key)).reads)
        .toEqual([ch.key]);
      const move = impact.moveChannels([ch.key], folder.key);
      const { token } = await client.impact.plan(move);
      await client.impact.apply(move, { token });
      expect(await textOf(program)).toBe(
        programText(`'${pathOf(top.name, folder.name, ch.name)}'`),
      );
      await renderChannelTree(top);
      const name = uniqueName("folder");
      await renameRow(folder.name, name);
      const edits = await findGroupOf("Text edited to the new paths");
      await within(edits).findByText(program.name);
      fireEvent.click(await findLastEnabledButton("Rename"));
      await waitFor(async () => expect(await nameOf(folder)).toBe(name));
      await waitFor(async () =>
        expect(await textOf(program)).toBe(
          programText(`'${pathOf(top.name, name, ch.name)}'`),
        ),
      );
    });

    it("should edit a program whose text does not parse, with a note", async () => {
      const top = await createFolder();
      const folder = await createFolder(top);
      const ch = await createChannel(folder);
      const broken = (path: string): string => `func a() f64 {\n    return ${path} +\n`;
      const program = await createProgramFrom(
        broken(pathOf(top.name, folder.name, ch.name)),
      );
      await renderChannelTree(top);
      const name = uniqueName("folder");
      await renameRow(folder.name, name);
      await screen.findByText(program.name);
      expect(screen.getByText("Text has errors")).toBeTruthy();
      fireEvent.click(await findLastEnabledButton("Rename"));
      await waitFor(async () => expect(await nameOf(folder)).toBe(name));
      await waitFor(async () =>
        expect(await textOf(program)).toBe(broken(pathOf(top.name, name, ch.name))),
      );
    });
  });

  describe("move", () => {
    it("should move a channel that no text names with no dialog", async () => {
      const top = await createFolder();
      const from = await createFolder(top);
      const to = await createFolder(top);
      const ch = await createChannel(from);
      await renderChannelTree(top);
      await openRow(from.name, ch.name);
      dragOnto(getTreeRow(ch.name), getTreeRow(to.name));
      await waitFor(async () => expect(await channelKeysIn(to)).toEqual([ch.key]));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    });

    it("should edit a program that names a channel of a moved folder on Move", async () => {
      const top = await createFolder();
      const folder = await createFolder(top);
      const to = await createFolder(top);
      const ch = await createChannel(folder);
      const program = await createProgram(pathOf(top.name, folder.name, ch.name));
      await renderChannelTree(top);
      await findTreeRow(folder.name);
      dragOnto(getTreeRow(folder.name), getTreeRow(to.name));
      await findDialog(`Move folder ${folder.name} to ${pathOf(top.name, to.name)}`);
      const edited = await findGroupOf("Text edited to the new paths");
      await within(edited).findByText(program.name);
      fireEvent.click(await findLastEnabledButton("Move"));
      await waitFor(async () =>
        expect(await textOf(program)).toBe(
          programText(pathOf(top.name, to.name, folder.name, ch.name)),
        ),
      );
      expect(await retrieveChildGroupKeys(client, group.resourceID(to.key))).toEqual([
        folder.key,
      ]);
    });

    it("should refuse a move onto a taken name before it lists a program to edit", async () => {
      const top = await createFolder();
      const from = await createFolder(top);
      const to = await createFolder(top);
      const ch = await createChannel(from);
      await createChannel(to, ch.name);
      const program = await createProgram(pathOf(top.name, from.name, ch.name));
      await renderChannelTree(top);
      await openRow(from.name, ch.name);
      dragOnto(getTreeRow(ch.name), getTreeRow(to.name));
      await screen.findByText(
        `A channel named ${ch.name} already exists in the same folder`,
      );
      expect(screen.queryByText(program.name)).toBeNull();
      expect(await channelKeysIn(from)).toEqual([ch.key]);
    });

    it("should list only the edited program for a calculated channel, beside a channel of its name and _time", async () => {
      const top = await createFolder();
      const from = await createFolder(top);
      const to = await createFolder(top);
      const { output } = await client.calculations.create({
        name: uniqueName("calc"),
        expression: "return 1.0",
        group: from.key,
      });
      const calc = await client.channels.retrieve(output);
      const time = await createChannel(to, `${calc.name}_time`);
      const program = await createProgram(pathOf(top.name, from.name, calc.name));
      await renderChannelTree(top);
      await openRow(from.name, calc.name);
      dragOnto(getTreeRow(calc.name), getTreeRow(to.name));
      const dialog = await findDialog(
        `Move channel ${calc.name} to ${pathOf(top.name, to.name)}`,
      );
      await within(dialog).findByText(/^Moves the channel\./);
      const edited = await findGroupOf("Text edited to the new path");
      await within(edited).findByText(program.name);
      expect(within(dialog).getAllByRole("region")).toEqual([edited]);
      fireEvent.click(await findLastEnabledButton("Move"));
      await waitFor(async () =>
        expect(await textOf(program)).toBe(
          programText(pathOf(top.name, to.name, calc.name)),
        ),
      );
      expect((await channelKeysIn(to)).sort()).toEqual([calc.key, time.key].sort());
    });

    it("should note a rename by another viewer while the move dialog asks", async () => {
      const top = await createFolder();
      const folder = await createFolder(top);
      const to = await createFolder(top);
      const ch = await createChannel(folder);
      const program = await createProgram(pathOf(top.name, folder.name, ch.name));
      await renderChannelTree(top);
      await findTreeRow(folder.name);
      dragOnto(getTreeRow(folder.name), getTreeRow(to.name));
      await findLastEnabledButton("Move");
      const other = uniqueName("folder");
      await renameElsewhere(folder, other);
      fireEvent.click(findLastButton("Move"));
      await screen.findByText(CHANGED);
      expect(await retrieveChildGroupKeys(client, group.resourceID(to.key))).toEqual(
        [],
      );
      await findDialog(`Move folder ${other} to ${pathOf(top.name, to.name)}`);
      fireEvent.click(await findLastEnabledButton("Move"));
      await waitFor(async () =>
        expect(await textOf(program)).toBe(
          programText(pathOf(top.name, to.name, other, ch.name)),
        ),
      );
    });

    it("should name the new path of the destination after another viewer renamed it", async () => {
      const top = await createFolder();
      const folder = await createFolder(top);
      const to = await createFolder(top);
      const ch = await createChannel(folder);
      const program = await createProgram(pathOf(top.name, folder.name, ch.name));
      await renderChannelTree(top);
      await findTreeRow(folder.name);
      dragOnto(getTreeRow(folder.name), getTreeRow(to.name));
      await findLastEnabledButton("Move");
      const other = uniqueName("folder");
      await renameElsewhere(to, other);
      fireEvent.click(findLastButton("Move"));
      await screen.findByText(CHANGED);
      await findDialog(`Move folder ${folder.name} to ${pathOf(top.name, other)}`);
      fireEvent.click(await findLastEnabledButton("Move"));
      await waitFor(async () =>
        expect(await textOf(program)).toBe(
          programText(pathOf(top.name, other, folder.name, ch.name)),
        ),
      );
    });

    it("should name a moved channel and its destination as another viewer renamed them", async () => {
      const top = await createFolder();
      const from = await createFolder(top);
      const to = await createFolder(top);
      const ch = await createChannel(from);
      const program = await createProgram(pathOf(top.name, from.name, ch.name));
      await renderChannelTree(top);
      await openRow(from.name, ch.name);
      dragOnto(getTreeRow(ch.name), getTreeRow(to.name));
      await findLastEnabledButton("Move");
      const name = uniqueName("ch");
      const rename = impact.renameChannel(ch.key, name);
      const { token } = await client.impact.plan(rename);
      await client.impact.apply(rename, { token });
      const other = uniqueName("folder");
      await renameElsewhere(to, other);
      fireEvent.click(findLastButton("Move"));
      await screen.findByText(CHANGED);
      await findDialog(`Move channel ${name} to ${pathOf(top.name, other)}`);
      fireEvent.click(await findLastEnabledButton("Move"));
      await waitFor(async () =>
        expect(await textOf(program)).toBe(programText(pathOf(top.name, other, name))),
      );
    });

    it("should keep the current path of the destination when a pick plans again after a refusal", async () => {
      const top = await createFolder();
      const from = await createFolder(top);
      const to = await createFolder(top);
      const name = uniqueName("ch");
      const { holder } = await createDeleted(to, name);
      await createChannel(from, name);
      await renderChannelTree(top);
      await openRow(from.name, name);
      dragOnto(getTreeRow(name), getTreeRow(to.name));
      await findLastEnabledButton("Move");
      const other = uniqueName("folder");
      await renameElsewhere(to, other);
      fireEvent.click(findLastButton("Move"));
      await screen.findByText(CHANGED);
      const title = `Move channel ${name} to ${pathOf(top.name, other)}`;
      await findDialog(title);
      const reconnect = await screen.findByRole("checkbox", {
        name: `${holder.name} Reconnect`,
      });
      await findLastEnabledButton("Move");
      fireEvent.click(reconnect);
      await waitFor(() => expect(reconnect).toHaveProperty("checked", false));
      await findLastEnabledButton("Move");
      expect(within(screen.getByRole("dialog")).getByText(title)).toBeTruthy();
    });

    it("should name a moved channel and its destination as the Core holds them while the change stream lags", async () => {
      const viewer = createTestClient();
      const changes = holdChanges(viewer);
      const top = await createFolder();
      const from = await createFolder(top);
      const to = await createFolder(top);
      const ch = await createChannel(from);
      await createProgram(pathOf(top.name, from.name, ch.name));
      await renderChannelTree(top, viewer);
      // The Console's other views hold the records in the client cache.
      await viewer.resources.retrieve([
        channel.resourceID(ch.key),
        group.resourceID(to.key),
      ]);
      await openRow(from.name, ch.name);
      dragOnto(getTreeRow(ch.name), getTreeRow(to.name));
      await findLastEnabledButton("Move");
      changes.engage();
      const name = uniqueName("ch");
      const rename = impact.renameChannel(ch.key, name);
      const { token } = await client.impact.plan(rename);
      await client.impact.apply(rename, { token });
      const other = uniqueName("folder");
      await renameElsewhere(to, other);
      fireEvent.click(findLastButton("Move"));
      await screen.findByText(CHANGED);
      await findDialog(`Move channel ${name} to ${pathOf(top.name, other)}`);
      expect(changes.held()).toBeGreaterThan(0);
      fireEvent.click(await findLastEnabledButton("Move"));
      await waitFor(async () => expect(await channelKeysIn(to)).toEqual([ch.key]));
    });

    it("should name the path of a destination that another viewer moved into a new folder while the change stream lags", async () => {
      const viewer = createTestClient();
      const changes = holdChanges(viewer);
      const top = await createFolder();
      const from = await createFolder(top);
      const to = await createFolder(top);
      const ch = await createChannel(from);
      await createProgram(pathOf(top.name, from.name, ch.name));
      await renderChannelTree(top, viewer);
      await openRow(from.name, ch.name);
      dragOnto(getTreeRow(ch.name), getTreeRow(to.name));
      await findLastEnabledButton("Move");
      changes.engage();
      // The held stream keeps mid out of the viewer's cache.
      const mid = await createFolder(top);
      const move = impact.moveGroups([to.key], mid.key);
      const { token } = await client.impact.plan(move);
      await client.impact.apply(move, { token });
      fireEvent.click(findLastButton("Move"));
      await screen.findByText(CHANGED);
      await findDialog(
        `Move channel ${ch.name} to ${pathOf(top.name, mid.name, to.name)}`,
      );
      expect(changes.held()).toBeGreaterThan(0);
      fireEvent.click(await findLastEnabledButton("Move"));
      await waitFor(async () => expect(await channelKeysIn(to)).toEqual([ch.key]));
    });

    it("should leave the folder where it was when the user cancels the move", async () => {
      const top = await createFolder();
      const folder = await createFolder(top);
      const to = await createFolder(top);
      const ch = await createChannel(folder);
      await createProgram(pathOf(top.name, folder.name, ch.name));
      await renderChannelTree(top);
      await findTreeRow(folder.name);
      dragOnto(getTreeRow(folder.name), getTreeRow(to.name));
      await findLastEnabledButton("Move");
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(await retrieveChildGroupKeys(client, group.resourceID(to.key))).toEqual(
        [],
      );
      expect(getTreeRow(folder.name)).toBeTruthy();
    });

    it("should reconnect a table that shows a deleted channel at the new path", async () => {
      const top = await createFolder();
      const from = await createFolder(top);
      const to = await createFolder(top);
      const name = uniqueName("ch");
      const { holder } = await createDeleted(to, name);
      const moved = await createChannel(from, name);
      await renderChannelTree(top);
      await openRow(from.name, name);
      dragOnto(getTreeRow(name), getTreeRow(to.name));
      await findDialog(`Move channel ${name} to ${pathOf(top.name, to.name)}`);
      const reconnects = await findGroupOf("Reconnects to the moved channel");
      await within(reconnects).findByText(holder.name);
      const replaced = await findGroupOf(
        "Older deleted channel replaced by the moved channel",
      );
      expect(replaced.textContent).toContain(pathOf(top.name, to.name, name));
      fireEvent.click(await findLastEnabledButton("Move"));
      await waitFor(async () => expect(await shownBy(holder)).toBe(moved.key));
    });

    it("should open with focus off the Reconnect checks, so Space clears none", async () => {
      const top = await createFolder();
      const from = await createFolder(top);
      const to = await createFolder(top);
      const name = uniqueName("ch");
      const { holders } = await createDeleted(to, name, 2);
      await createChannel(from, name);
      await renderChannelTree(top);
      await openRow(from.name, name);
      dragOnto(getTreeRow(name), getTreeRow(to.name));
      const all = await screen.findByRole("checkbox", { name: "Reconnect all" });
      const dialog = screen.getByRole("dialog");
      await waitFor(() => expect(dialog.contains(document.activeElement)).toBe(true));
      expect(document.activeElement?.matches("input")).toBe(false);
      await userEvent.keyboard(" ");
      expect(all).toHaveProperty("checked", true);
      for (const holder of holders)
        expect(
          screen.getByRole("checkbox", { name: `${holder.name} Reconnect` }),
        ).toHaveProperty("checked", true);
    });

    it("should keep a table on the deleted channel when the user clears Reconnect", async () => {
      const top = await createFolder();
      const from = await createFolder(top);
      const to = await createFolder(top);
      const name = uniqueName("ch");
      const { deleted, holder } = await createDeleted(to, name);
      const moved = await createChannel(from, name);
      await renderChannelTree(top);
      await openRow(from.name, name);
      dragOnto(getTreeRow(name), getTreeRow(to.name));
      const reconnect = await screen.findByRole("checkbox", {
        name: `${holder.name} Reconnect`,
      });
      expect(reconnect).toHaveProperty("checked", true);
      fireEvent.click(reconnect);
      await waitFor(() => expect(reconnect).toHaveProperty("checked", false));
      fireEvent.click(await findLastEnabledButton("Move"));
      await waitFor(async () => expect(await channelKeysIn(to)).toContain(moved.key));
      expect(await shownBy(holder, createTestClient())).toBe(deleted.key);
    });

    it("should keep every table on the deleted channel when the user clears Reconnect all", async () => {
      const top = await createFolder();
      const from = await createFolder(top);
      const to = await createFolder(top);
      const name = uniqueName("ch");
      const { deleted, holders } = await createDeleted(to, name, 2);
      const moved = await createChannel(from, name);
      await renderChannelTree(top);
      await openRow(from.name, name);
      dragOnto(getTreeRow(name), getTreeRow(to.name));
      fireEvent.click(await screen.findByRole("checkbox", { name: "Reconnect all" }));
      await waitFor(() =>
        expect(screen.getByRole("checkbox", { name: "Reconnect all" })).toHaveProperty(
          "checked",
          false,
        ),
      );
      for (const holder of holders)
        expect(
          screen.getByRole("checkbox", { name: `${holder.name} Reconnect` }),
        ).toHaveProperty("checked", false);
      fireEvent.click(await findLastEnabledButton("Move"));
      await waitFor(async () => expect(await channelKeysIn(to)).toContain(moved.key));
      const reader = createTestClient();
      for (const holder of holders)
        expect(await shownBy(holder, reader)).toBe(deleted.key);
    });
  });

  it("should ungroup a device group with no plan", async () => {
    const parent = await client.groups.create({
      scope: "device",
      name: uniqueName("devices"),
    });
    const child = await client.groups.create({
      parent: group.resourceID(parent.key),
      name: uniqueName("devices"),
    });
    const grandchild = await client.groups.create({
      parent: group.resourceID(child.key),
      name: uniqueName("devices"),
    });
    assertDefined(DeviceGroup.ContextMenu);
    await renderTreeContextMenu(DeviceGroup.ContextMenu, {
      client,
      resources: [folderResource(parent), folderResource(child)],
      selected: [group.resourceID(child.key)],
      rootID: Device.SCOPE_RESOURCE_ID,
      parentID: group.resourceID(parent.key),
    });
    fireEvent.click(await screen.findByText("Delete folder only"));
    await waitFor(async () =>
      expect(
        await retrieveChildGroupKeys(client, group.resourceID(parent.key)),
      ).toEqual([grandchild.key]),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });
});

describe("folder drop outside a folder row", () => {
  const roles = new RoleClients(client);

  it("should move a channel in a folder to the top when dropped below the rows", async () => {
    const top = await createFolder();
    const from = await createFolder(top);
    const ch = await createChannel(from);
    await renderChannelTree(top);
    await openRow(from.name, ch.name);
    const area = await findTreeRootDrop();
    const dataTransfer = new DataTransfer();
    fireEvent.dragStart(getTreeRow(ch.name), { dataTransfer });
    await waitFor(() => expect(area.hasAttribute("data-droppable")).toBe(true));
    fireEvent.dragOver(area, { dataTransfer });
    fireEvent.drop(area, { dataTransfer });
    await waitFor(async () =>
      expect((await client.channels.retrieve(ch.key)).group).toBeUndefined(),
    );
  });

  it("should move a channel into the folder of the channel row it drops on", async () => {
    const top = await createFolder();
    const from = await createFolder(top);
    const to = await createFolder(top);
    const ch = await createChannel(from);
    const beside = await createChannel(to);
    await renderChannelTree(top);
    await openRow(from.name, ch.name);
    await openRow(to.name, beside.name);
    dragOnto(getTreeRow(ch.name), getTreeRow(beside.name));
    await waitFor(async () =>
      expect((await channelKeysIn(to)).sort()).toEqual([ch.key, beside.key].sort()),
    );
  });

  it("should refuse a drop below the rows without permission to move", async () => {
    const top = await createFolder();
    const from = await createFolder(top);
    const ch = await createChannel(from);
    await renderChannelTree(top, await roles.get("Viewer"));
    await openRow(from.name, ch.name);
    const area = await findTreeRootDrop();
    const dataTransfer = new DataTransfer();
    fireEvent.dragStart(getTreeRow(ch.name), { dataTransfer });
    await act(async () => {});
    fireEvent.dragOver(area, { dataTransfer });
    expect(area.hasAttribute("data-droppable")).toBe(false);
    fireEvent.drop(area, { dataTransfer });
    expect((await client.channels.retrieve(ch.key)).group).toBe(from.key);
  });

  it("should refuse a drop that leaves the channel in its folder", async () => {
    const top = await createFolder();
    const from = await createFolder(top);
    const ch = await createChannel(from);
    const beside = await createChannel(from);
    await renderChannelTree(top);
    await openRow(from.name, ch.name);
    await findTreeRow(beside.name);
    const dataTransfer = new DataTransfer();
    fireEvent.dragStart(getTreeRow(ch.name), { dataTransfer });
    await act(async () => {});
    fireEvent.dragOver(getTreeRow(beside.name), { dataTransfer });
    expect(getTreeRow(beside.name).hasAttribute("data-drag-over")).toBe(false);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("should refuse a drop of a folder on a channel inside it", async () => {
    const top = await createFolder();
    const folder = await createFolder(top);
    const ch = await createChannel(folder);
    await renderChannelTree(top);
    await openRow(folder.name, ch.name);
    const dataTransfer = new DataTransfer();
    fireEvent.dragStart(getTreeRow(folder.name), { dataTransfer });
    await act(async () => {});
    fireEvent.dragOver(getTreeRow(ch.name), { dataTransfer });
    expect(getTreeRow(ch.name).hasAttribute("data-drag-over")).toBe(false);
    fireEvent.drop(getTreeRow(ch.name), { dataTransfer });
    expect(await retrieveChildGroupKeys(client, group.resourceID(top.key))).toEqual([
      folder.key,
    ]);
  });

  it("should move a rack in a group to the top of the device tree", async () => {
    const g = await client.groups.create({ scope: "device", name: uniqueName("g") });
    const r = await client.racks.create({ name: uniqueName("rack") });
    await client.batch.send(
      client.groups.moveRequests([rack.resourceID(r.key)], group.resourceID(g.key)),
    );
    await renderLiveTree({
      client,
      root: Device.SCOPE_RESOURCE_ID,
      items: { ...Rack.TREE_ITEMS, group: DeviceGroup },
      rootItems: { device: DeviceGroup },
      listRoot: (c) => [
        Tree.createSource(
          c.groups,
          { where: { key: { in: [g.key] } } },
          Tree.toResource("group"),
        ),
      ],
    });
    await openRow(g.name, r.name);
    dragOnto(getTreeRow(r.name), await findTreeRootDrop());
    await waitFor(async () =>
      expect(
        (await client.racks.retrieve({ where: { groups: [g.key] } })).map(
          ({ key }) => key,
        ),
      ).toEqual([]),
    );
  });
});
