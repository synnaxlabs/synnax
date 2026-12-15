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
  resource,
  type table,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Channel } from "@/feature/channel";
import { Group } from "@/feature/group";
import { findLastButton } from "@/platform/modals/testutil";
import { Tree } from "@/platform/tree";
import {
  createResource,
  expandTreeRow,
  findTreeRow,
  getTreeRow,
  openTreeRowContextMenu,
  renderLiveTree,
  renderTreeContextMenu,
  retrieveChildGroupKeys,
} from "@/platform/tree/testutil";
import { awaitTextEditingElement, commitTextEdit, dragOnto } from "@/testutil";

const client = createTestClient();
// A second Console that changes the same records while the first one asks.
const other = createTestClient();

const ChannelFolder = Group.createTreeItems([Channel.GROUP_MEMBER]).group;
const CHANNEL_ITEMS = { ...Channel.TREE_ITEMS, group: ChannelFolder };

const createFolder = async (parent?: group.Group, name?: string) =>
  await client.groups.create({
    ...(parent == null
      ? { scope: "channel" }
      : { parent: group.resourceID(parent.key) }),
    name: name ?? uniqueName("folder"),
  });

/** Creates a channel in folder, or at the top when folder is absent. */
const createChannel = async (folder?: group.Group): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.FLOAT32,
    virtual: true,
    ...(folder == null ? {} : { group: folder.key }),
  });

const pathOf = (...names: string[]): string => names.join(".");

const programText = (path: string): string => `func a() f32 {\n    return ${path}\n}`;

const createProgram = async (path: string): Promise<arc.Arc> =>
  await client.arcs.create({
    name: uniqueName("program"),
    type: "automation",
    source: { mode: "text", text: { raw: programText(path) } },
  });

/** Waits until program reads ch, which the Core stores after it compiles the text. */
const awaitReads = async (program: arc.Arc, ch: channel.Channel): Promise<void> =>
  await waitFor(async () =>
    expect((await client.arcs.retrieve(program.key)).reads).toEqual([ch.key]),
  );

/** Moves ch into folder, through a plan of what the move changes. */
const moveInto = async (ch: channel.Channel, folder: group.Group): Promise<void> => {
  const change = impact.moveChannels([ch.key], folder.key);
  const { token } = await client.impact.plan(change);
  await client.impact.apply(change, { token });
};

const textOf = async (program: arc.Arc, from = client): Promise<string> => {
  const { source } = await from.arcs.retrieve(program.key);
  if (source.mode !== "text") throw new Error("expected a program written as text");
  return source.text.raw;
};

/**
 * Creates a channel named name in folder that a table shows, then deletes it. The table
 * keeps its link, so the Core keeps the deleted channel at its path.
 */
const createDeleted = async (
  folder: group.Group,
  name: string,
): Promise<{ deleted: channel.Channel; holder: table.Table }> => {
  const deleted = await client.channels.create({
    name,
    dataType: DataType.FLOAT32,
    virtual: true,
    group: folder.key,
  });
  const proj = await client.projects.create({ name: uniqueName("proj") });
  const holder = await client.tables.create({
    project: proj.key,
    name: uniqueName("table"),
    columns: [{ key: "a" }],
    rows: [
      {
        key: "r",
        cells: [{ key: "a", config: { variant: "value", channel: deleted.key } }],
      },
    ],
  });
  const change = impact.deleteChannels([deleted.key]);
  const { token } = await client.impact.plan(change);
  await client.impact.apply(change, { token });
  return { deleted, holder };
};

/** Returns the channel that the cell of holder shows on the Core. */
const shownBy = async (holder: table.Table): Promise<channel.Key | undefined> => {
  const { rows } = await createTestClient().tables.retrieve(holder.key);
  const config = rows[0]?.cells[0]?.config;
  return config?.variant === "value" ? config.channel : undefined;
};

const nameOf = async (g: group.Group, from = client): Promise<string> =>
  (await from.groups.retrieve({ key: g.key })).name;

/** Renders the channel tree with top as its one top folder, and opens top. */
const renderChannelTree = async (top: group.Group): Promise<void> => {
  await renderLiveTree({
    client,
    root: channel.TYPE_RESOURCE_ID,
    items: CHANNEL_ITEMS,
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

const renameRow = async (from: string, to: string): Promise<void> => {
  await findTreeRow(from);
  await openTreeRowContextMenu(from);
  fireEvent.click(await screen.findByText("Rename"));
  commitTextEdit(await awaitTextEditingElement(), to);
};

const findEnabled = async (verb: string): Promise<HTMLButtonElement> => {
  let button: HTMLButtonElement | null = null;
  await waitFor(() => {
    button = findLastButton(verb);
    expect(button.getAttribute("aria-disabled")).toBeNull();
  });
  assertDefined(button);
  return button;
};

/**
 * Waits until the dialog titled title shows. A new modal can draw nothing for its first
 * 300 ms, and a role query skips it then, so the next press reaches a dialog that the
 * user sees. The dialog before it can still be closing.
 */
const findDialog = async (title: string): Promise<void> => {
  await screen.findByRole("dialog", { name: title });
};

/** Counts the tree rows that show text. */
const countRows = (text: string): number =>
  screen.queryAllByText(text).filter((el) => el.closest("[role='dialog']") == null)
    .length;

/** Renames the folder from the other Console, through a plan of what it changes. */
const renameFromOther = async (folder: group.Group, name: string): Promise<void> => {
  const change = impact.renameGroup(folder.key, name);
  const { token } = await other.impact.plan(change);
  await other.impact.apply(change, { token });
};

const STALE = "These records changed. Check them again.";

const nodeKey = (g: group.Group) => resource.idToString(group.resourceID(g.key));

/** Opens the menu of folder, under parent, and presses Ungroup. */
const pressUngroup = async (folder: group.Group, parent: group.Group) => {
  const nodes: PTree.Node<string>[] = [
    { key: nodeKey(parent), children: [{ key: nodeKey(folder), children: undefined }] },
  ];
  assertDefined(ChannelFolder.ContextMenu);
  await renderTreeContextMenu(ChannelFolder.ContextMenu, {
    client,
    resources: [
      createResource(group.resourceID(parent.key), parent.name),
      createResource(group.resourceID(folder.key), folder.name),
    ],
    selected: [group.resourceID(folder.key)],
    parentID: group.resourceID(parent.key),
    stateOverrides: { nodes, expanded: [nodeKey(parent)] },
  });
  fireEvent.click(await screen.findByText("Ungroup"));
};

describe("channel folder rename and move checks", () => {
  it("should show the old name after Cancel when the Core refuses a folder rename", async () => {
    const top = await createFolder();
    const folder = await createFolder(top);
    const sibling = await createFolder(top);
    await createChannel(folder);
    await renderChannelTree(top);
    await renameRow(folder.name, sibling.name);
    await screen.findByRole("dialog");
    await screen.findByText("Failed to rename group");
    fireEvent.click(findLastButton("Cancel"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await findTreeRow(folder.name);
    expect(countRows(sibling.name)).toBe(1);
    expect(await nameOf(folder, createTestClient())).toBe(folder.name);
  });

  it("should show the other viewer's name after Cancel of a rename it overtook", async () => {
    const top = await createFolder();
    const folder = await createFolder(top);
    const ch = await createChannel(folder);
    await createProgram(pathOf(top.name, folder.name, ch.name));
    await renderChannelTree(top);
    const mine = uniqueName("mine");
    const theirs = uniqueName("theirs");
    await renameRow(folder.name, mine);
    await findDialog(`Rename group ${folder.name} to ${mine}`);
    await findEnabled("Rename");
    await renameFromOther(folder, theirs);
    fireEvent.click(findLastButton("Cancel"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await findTreeRow(theirs);
    expect(countRows(folder.name)).toBe(0);
    expect(countRows(mine)).toBe(0);
    expect(await nameOf(folder, createTestClient())).toBe(theirs);
  });

  it("should apply the rename and edit the text after another viewer renamed the folder", async () => {
    const top = await createFolder();
    const folder = await createFolder(top);
    const ch = await createChannel(folder);
    const program = await createProgram(pathOf(top.name, folder.name, ch.name));
    await renderChannelTree(top);
    const mine = uniqueName("mine");
    const theirs = uniqueName("theirs");
    await renameRow(folder.name, mine);
    await findDialog(`Rename group ${folder.name} to ${mine}`);
    await findEnabled("Rename");
    await renameFromOther(folder, theirs);
    await waitFor(async () =>
      expect(await textOf(program)).toBe(
        programText(pathOf(top.name, theirs, ch.name)),
      ),
    );
    fireEvent.click(await findEnabled("Rename"));
    await screen.findByText(STALE);
    expect(await nameOf(folder, createTestClient())).toBe(theirs);
    fireEvent.click(await findEnabled("Rename"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(async () => expect(await nameOf(folder)).toBe(mine));
    await waitFor(async () =>
      expect(await textOf(program)).toBe(programText(pathOf(top.name, mine, ch.name))),
    );
    await findTreeRow(mine);
    expect(countRows(theirs)).toBe(0);
  });

  it("should move a dragged folder and channel through two dialogs to the same path", async () => {
    const top = await createFolder();
    const folder = await createFolder(top);
    const to = await createFolder(top);
    const inner = await createChannel(folder);
    const ch = await createChannel(top);
    const folderProgram = await createProgram(
      pathOf(top.name, folder.name, inner.name),
    );
    const channelProgram = await createProgram(pathOf(top.name, ch.name));
    await renderChannelTree(top);
    await findTreeRow(ch.name);
    await findTreeRow(folder.name);
    fireEvent.click(getTreeRow(folder.name));
    fireEvent.click(getTreeRow(ch.name), { ctrlKey: true });
    dragOnto(getTreeRow(ch.name), getTreeRow(to.name));
    await findDialog(`Move group ${folder.name} to ${pathOf(top.name, to.name)}`);
    fireEvent.click(await findEnabled("Move"));
    await findDialog(`Move channel ${ch.name} to ${pathOf(top.name, to.name)}`);
    fireEvent.click(await findEnabled("Move"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(async () =>
      expect(await retrieveChildGroupKeys(client, group.resourceID(to.key))).toEqual([
        folder.key,
      ]),
    );
    await waitFor(async () =>
      expect((await client.channels.retrieve(ch.key)).group).toBe(to.key),
    );
    await waitFor(async () =>
      expect(await textOf(folderProgram)).toBe(
        programText(pathOf(top.name, to.name, folder.name, inner.name)),
      ),
    );
    await waitFor(async () =>
      expect(await textOf(channelProgram)).toBe(
        programText(pathOf(top.name, to.name, ch.name)),
      ),
    );
  });

  it("should list and edit a program that names a channel of a folder below the ungrouped one", async () => {
    const parent = await createFolder();
    const folder = await createFolder(parent);
    const sub = await createFolder(folder);
    const ch = await createChannel(sub);
    const program = await createProgram(
      pathOf(parent.name, folder.name, sub.name, ch.name),
    );
    await pressUngroup(folder, parent);
    await findDialog(`Ungroup ${folder.name}`);
    const edited = await screen.findByRole("region", {
      name: "Text edited to the new paths",
    });
    await within(edited).findByText(program.name);
    fireEvent.click(await findEnabled("Ungroup"));
    await waitFor(async () =>
      expect(await textOf(program)).toBe(
        programText(pathOf(parent.name, sub.name, ch.name)),
      ),
    );
  });

  it("should keep the deleted channel of a channel rename when Reconnect is cleared", async () => {
    const top = await createFolder();
    const name = uniqueName("ch");
    const { deleted, holder } = await createDeleted(top, name);
    const ch = await createChannel(top);
    await renderChannelTree(top);
    await renameRow(ch.name, name);
    await findDialog(`Rename channel ${ch.name} to ${name}`);
    const reconnect = await screen.findByRole("checkbox", {
      name: `${holder.name} Reconnect`,
    });
    const dialog = screen.getByRole("dialog");
    await waitFor(() => expect(dialog.contains(document.activeElement)).toBe(true));
    expect(document.activeElement?.matches("input")).toBe(false);
    await userEvent.keyboard(" ");
    expect(reconnect).toHaveProperty("checked", true);
    fireEvent.click(reconnect);
    await waitFor(() => expect(reconnect).toHaveProperty("checked", false));
    fireEvent.click(await findEnabled("Rename"));
    await waitFor(async () =>
      expect((await client.channels.retrieve(ch.key)).name).toBe(name),
    );
    expect(await shownBy(holder)).toBe(deleted.key);
    await waitFor(() => expect(countRows(ch.name)).toBe(0));
  });

  it("should edit a kept bare name to the path that the ungroup gives its channel", async () => {
    const parent = await createFolder();
    const folder = await createFolder(parent, `rig ${uniqueName("folder")}`);
    const ch = await createChannel();
    const program = await createProgram(ch.name);
    await awaitReads(program, ch);
    // Arc cannot read the path of folder, so the move keeps the bare name.
    await moveInto(ch, folder);
    expect(await textOf(program, createTestClient())).toBe(programText(ch.name));
    await pressUngroup(folder, parent);
    await findDialog(`Ungroup ${folder.name}`);
    const edited = await screen.findByRole("region", {
      name: "Text edited to the new paths",
    });
    await within(edited).findByText(program.name);
    expect(within(edited).queryByText("Bare name")).toBeNull();
    fireEvent.click(await findEnabled("Ungroup"));
    await waitFor(async () =>
      expect(await textOf(program)).toBe(programText(pathOf(parent.name, ch.name))),
    );
    await waitFor(async () =>
      expect((await client.channels.retrieve(ch.key)).group).toBe(parent.key),
    );
    await awaitReads(program, ch);
  });
});
