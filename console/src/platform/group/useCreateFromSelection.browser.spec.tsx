// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type arc, channel, DataType, group, NotFoundError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Group } from "@/platform/group";
import { findLastButton, findModalWithText } from "@/platform/modals/testutil";
import { Tree } from "@/platform/tree";
import {
  createScopeTree,
  expandTreeRow,
  findTreeRow,
  itemName,
  renderLiveTree,
  retrieveChildGroupKeys,
  searchTree,
} from "@/platform/tree/testutil";
import {
  awaitTextEditingElement,
  awaitTextEditingExit,
  commitTextEdit,
  uniqueToken,
} from "@/testutil";

const client = createTestClient();

const GroupSelectionMenu = (props: Tree.ContextMenuProps): ReactElement => {
  const createFromSelection = Group.useCreateFromSelection();
  return <button onClick={() => createFromSelection(props)}>group selection</button>;
};

const useGroupSearch = Tree.createSearch({
  noun: "groups",
  useMatches: Group.useMatches,
  usePlacement: Group.usePlacement,
});

const createContainer = async () =>
  await client.groups.create({ scope: "channel", name: uniqueName("container") });

const renderScopeTree = async (container: group.Group, search?: Tree.UseSearch) =>
  await renderLiveTree({
    client,
    root: channel.TYPE_RESOURCE_ID,
    search,
    ...createScopeTree(container.key, { ContextMenu: GroupSelectionMenu }),
  });

// a and b sit in sub, which sits in the container. Only a and b match the token.
const setupSearch = async () => {
  const tok = uniqueToken();
  const container = await createContainer();
  const sub = await client.groups.create({
    parent: group.resourceID(container.key),
    name: uniqueName("sub"),
  });
  const subID = group.resourceID(sub.key);
  const a = await client.groups.create({ parent: subID, name: `${tok} a` });
  const b = await client.groups.create({ parent: subID, name: `${tok} b` });
  await renderScopeTree(container, useGroupSearch);
  searchTree(tok);
  fireEvent.click(await findTreeRow(itemName(a.name)));
  const rowB = await findTreeRow(itemName(b.name));
  fireEvent.click(rowB, { ctrlKey: true });
  fireEvent.contextMenu(rowB);
  fireEvent.click(await screen.findByText("group selection"));
  return { tok, subID, a, b };
};

const groupSelection = async (first: string, last: string) => {
  fireEvent.click(await findTreeRow(first));
  const lastRow = await findTreeRow(last);
  fireEvent.click(lastRow, { ctrlKey: true });
  fireEvent.contextMenu(lastRow);
  fireEvent.click(await screen.findByText("group selection"));
  return await awaitTextEditingElement();
};

const setup = async () => {
  const container = await createContainer();
  const containerID = group.resourceID(container.key);
  const a = await client.groups.create({
    parent: containerID,
    name: uniqueName("child_a"),
  });
  const b = await client.groups.create({
    parent: containerID,
    name: uniqueName("child_b"),
  });
  await renderScopeTree(container);
  await screen.findByText(a.name);
  await screen.findByText(b.name);
  const editable = await groupSelection(a.name, b.name);
  return { containerID, a, b, editable };
};

const findGroup = async (name: string): Promise<group.Group> =>
  await waitFor(async () => {
    const [found] = await client.groups.retrieve({ searchTerm: name });
    if (found?.name !== name) throw new Error(`group ${name} not created`);
    return found;
  });

// The move reaches the client cache before the Core commits it, so a parent that reads
// as regrouped does not mean the new group holds its children yet.
const expectGrouped = async (key: group.Key, members: group.Group[]): Promise<void> =>
  await waitFor(async () =>
    expect(
      (await retrieveChildGroupKeys(client, group.resourceID(key))).sort(),
    ).toEqual(members.map((m) => m.key).sort()),
  );

const createChannel = async (container: group.Group): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.FLOAT32,
    virtual: true,
    group: container.key,
  });

/** Creates a program whose text names the channel at the path of handles. */
const createProgram = async (...handles: string[]): Promise<arc.Arc> =>
  await client.arcs.create({
    name: uniqueName("program"),
    type: "automation",
    source: {
      mode: "text",
      text: { raw: `func a() f64 {\n    return ${handles.join(".")}\n}` },
    },
  });

/**
 * Renders the channels of container, each of which offers Move to new folder. A
 * selection of groups and channels offers the Console's menu for a selection of mixed
 * types.
 */
const renderChannels = async (container: group.Group): Promise<void> => {
  const { items, listRoot } = createScopeTree(container.key, {
    ContextMenu: GroupSelectionMenu,
  });
  await renderLiveTree({
    client,
    root: channel.TYPE_RESOURCE_ID,
    contextMenus: Group.TREE_CONTEXT_MENUS,
    items: { ...items, channel: Tree.createItem({ ContextMenu: GroupSelectionMenu }) },
    listRoot,
  });
};

const channelKeysIn = async (g: group.Group): Promise<channel.Key[]> =>
  (await client.channels.retrieve({ where: { groups: [g.key] } }))
    .map(({ key }) => key)
    .sort();

const expectGroupGone = async (key: group.Key): Promise<void> =>
  await waitFor(async () => {
    await expect(client.groups.retrieve({ key })).rejects.toSatisfy((e) =>
      NotFoundError.matches(e),
    );
  });

describe("useCreateFromSelection", () => {
  it("should group a selection at the root under a new top-level group", async () => {
    const { containerID, a, b, editable } = await setup();
    const name = uniqueName("grp");
    await act(async () => {
      commitTextEdit(editable, name);
    });
    const created = await findGroup(name);
    expect(created.scope).toBe("channel");
    expect(created.parent).toBeUndefined();
    await expectGrouped(created.key, [a, b]);
    expect(await retrieveChildGroupKeys(client, containerID)).toEqual([]);
  });

  it("should group a nested selection under its non-root parent", async () => {
    const container = await createContainer();
    const sub = await client.groups.create({
      parent: group.resourceID(container.key),
      name: uniqueName("sub"),
    });
    const subID = group.resourceID(sub.key);
    const a = await client.groups.create({ parent: subID, name: uniqueName("nest_a") });
    const b = await client.groups.create({ parent: subID, name: uniqueName("nest_b") });
    await renderScopeTree(container);
    await screen.findByText(sub.name);
    expandTreeRow(sub.name);
    await screen.findByText(a.name);
    await screen.findByText(b.name);
    const editable = await groupSelection(a.name, b.name);
    const name = uniqueName("grp");
    await act(async () => {
      commitTextEdit(editable, name);
    });
    const created = await findGroup(name);
    expect(created.parent).toEqual(subID);
    await expectGrouped(created.key, [a, b]);
  });

  it("should group items under different parents in their nearest common parent", async () => {
    const container = await createContainer();
    const containerID = group.resourceID(container.key);
    const outer = await client.groups.create({
      parent: containerID,
      name: uniqueName("outer"),
    });
    const outerID = group.resourceID(outer.key);
    const loose = await client.groups.create({
      parent: outerID,
      name: uniqueName("loose"),
    });
    const folder = await client.groups.create({
      parent: outerID,
      name: uniqueName("folder"),
    });
    const nested = await client.groups.create({
      parent: group.resourceID(folder.key),
      name: uniqueName("nested"),
    });
    await renderScopeTree(container);
    await screen.findByText(outer.name);
    expandTreeRow(outer.name);
    await screen.findByText(folder.name);
    expandTreeRow(folder.name);
    await screen.findByText(nested.name);
    const editable = await groupSelection(loose.name, nested.name);
    const name = uniqueName("grp");
    await act(async () => {
      commitTextEdit(editable, name);
    });
    const created = await findGroup(name);
    expect(created.parent).toEqual(outerID);
    await expectGrouped(created.key, [loose, nested]);
    expect(await retrieveChildGroupKeys(client, group.resourceID(folder.key))).toEqual(
      [],
    );
  });

  it("should group search results under their real parent", async () => {
    const { subID, a, b } = await setupSearch();
    const editable = await awaitTextEditingElement();
    const name = uniqueName("grp");
    await act(async () => {
      commitTextEdit(editable, name);
    });
    const created = await findGroup(name);
    expect(created.parent).toEqual(subID);
    await waitFor(async () =>
      expect(await retrieveChildGroupKeys(client, subID)).toEqual([created.key]),
    );
    await expectGrouped(created.key, [a, b]);
  });

  it("should keep the new group in search results while a match arrives", async () => {
    const { tok, subID, a, b } = await setupSearch();
    await awaitTextEditingElement();
    const late = await client.groups.create({ parent: subID, name: `${tok} c` });
    await findTreeRow(itemName(late.name));
    const name = uniqueName("grp");
    const editable = await awaitTextEditingElement();
    await act(async () => {
      commitTextEdit(editable, name);
    });
    const created = await findGroup(name);
    expect(created.parent).toEqual(subID);
    await expectGrouped(created.key, [a, b]);
  });

  it("should start the rename when the selection sits below the window", async () => {
    const container = await createContainer();
    const containerID = group.resourceID(container.key);
    const names = Array.from({ length: 150 }, (_, i) =>
      uniqueName(`child-${String(i).padStart(3, "0")}`),
    );
    for (const name of names) await client.groups.create({ parent: containerID, name });
    await renderScopeTree(container);
    await screen.findByText(names[0]);
    const [secondToLast, last] = names.slice(-2);
    const editable = await groupSelection(secondToLast, last);
    const name = uniqueName("grp");
    await act(async () => {
      commitTextEdit(editable, name);
    });
    const created = await findGroup(name);
    await waitFor(async () =>
      expect(await retrieveChildGroupKeys(client, containerID)).toHaveLength(
        names.length - 2,
      ),
    );
    expect(
      await retrieveChildGroupKeys(client, group.resourceID(created.key)),
    ).toHaveLength(2);
  });

  it("should not create a group and should restore the tree when the rename is empty", async () => {
    const { containerID, a, b, editable } = await setup();
    await act(async () => {
      commitTextEdit(editable, "");
    });
    await awaitTextEditingExit();
    await waitFor(() => {
      expect(screen.getByText(a.name)).toBeTruthy();
      expect(screen.getByText(b.name)).toBeTruthy();
    });
    expect((await retrieveChildGroupKeys(client, containerID)).sort()).toEqual(
      [a.key, b.key].sort(),
    );
  });

  it("should not create a group and should restore the tree when the rename is escaped", async () => {
    const { containerID, a, b, editable } = await setup();
    await act(async () => {
      fireEvent.keyDown(editable, { key: "Escape" });
    });
    await awaitTextEditingExit();
    await waitFor(() => {
      expect(screen.getByText(a.name)).toBeTruthy();
      expect(screen.getByText(b.name)).toBeTruthy();
    });
    expect((await retrieveChildGroupKeys(client, containerID)).sort()).toEqual(
      [a.key, b.key].sort(),
    );
  });
});

describe("useCreateFromSelection in the channel tree", () => {
  it("should group channels that no text names with no dialog", async () => {
    const container = await createContainer();
    const a = await createChannel(container);
    const b = await createChannel(container);
    await renderChannels(container);
    const editable = await groupSelection(a.name, b.name);
    const name = uniqueName("grp");
    await act(async () => {
      commitTextEdit(editable, name);
    });
    const created = await findGroup(name);
    await waitFor(async () =>
      expect(await channelKeysIn(created)).toEqual([a.key, b.key].sort()),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("should delete the new group and leave the channels in place on Cancel", async () => {
    const container = await createContainer();
    const a = await createChannel(container);
    const b = await createChannel(container);
    await createProgram(container.handle, a.handle);
    await renderChannels(container);
    const editable = await groupSelection(a.name, b.name);
    const name = uniqueName("grp");
    await act(async () => {
      commitTextEdit(editable, name);
    });
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText(`Move 2 channels to ${name}`);
    const created = await findGroup(name);
    fireEvent.click(findLastButton("Cancel"));
    await expectGroupGone(created.key);
    expect(await channelKeysIn(container)).toEqual([a.key, b.key].sort());
  });

  it("should name the path of the new group under its parents in the dialog", async () => {
    const container = await createContainer();
    const outer = await client.groups.create({
      parent: group.resourceID(container.key),
      name: uniqueName("outer"),
    });
    const inner = await client.groups.create({
      parent: group.resourceID(outer.key),
      name: uniqueName("inner"),
    });
    const a = await createChannel(inner);
    const b = await createChannel(inner);
    await createProgram(container.handle, outer.handle, inner.handle, a.handle);
    await renderChannels(container);
    await findTreeRow(outer.name);
    expandTreeRow(outer.name);
    await findTreeRow(inner.name);
    expandTreeRow(inner.name);
    const editable = await groupSelection(a.name, b.name);
    const name = uniqueName("grp");
    await act(async () => {
      commitTextEdit(editable, name);
    });
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText(
      `Move 2 channels to ${outer.name}.${inner.name}.${name}`,
    );
    const created = await findGroup(name);
    fireEvent.click(findLastButton("Cancel"));
    await expectGroupGone(created.key);
  });

  it("should show a failed plan, and delete the new group when the dialog closes", async () => {
    const plan = vi
      .spyOn(client.impact, "plan")
      .mockRejectedValueOnce(new Error("the plan failed"));
    onTestFinished(() => plan.mockRestore());
    const container = await createContainer();
    const a = await createChannel(container);
    const b = await createChannel(container);
    await renderChannels(container);
    const editable = await groupSelection(a.name, b.name);
    const name = uniqueName("grp");
    await act(async () => {
      commitTextEdit(editable, name);
    });
    const dialog = await findModalWithText(
      "Failed to list the records that this move touches",
    );
    within(dialog).getByText("The plan failed");
    const created = await findGroup(name);
    fireEvent.click(findLastButton("Cancel"));
    await expectGroupGone(created.key);
    expect(await channelKeysIn(container)).toEqual([a.key, b.key].sort());
  });

  /**
   * Groups a selection of a group and a channel of a new container. A program names the
   * channel in the group and one names the channel, so each move opens the dialog.
   */
  const groupMixedSelection = async () => {
    const container = await createContainer();
    const sub = await client.groups.create({
      parent: group.resourceID(container.key),
      name: uniqueName("sub"),
    });
    const inSub = await createChannel(sub);
    const ch = await createChannel(container);
    await createProgram(container.handle, sub.handle, inSub.handle);
    await createProgram(container.handle, ch.handle);
    await renderChannels(container);
    fireEvent.click(await findTreeRow(sub.name));
    const chRow = await findTreeRow(ch.name);
    fireEvent.click(chRow, { ctrlKey: true });
    fireEvent.contextMenu(chRow);
    fireEvent.click(await screen.findByText("Move to new folder"));
    const editable = await awaitTextEditingElement();
    const name = uniqueName("grp");
    await act(async () => {
      commitTextEdit(editable, name);
    });
    return { container, sub, ch, name };
  };

  it("should not ask about the channels when the user cancels the move of the groups", async () => {
    const { container, sub, ch, name } = await groupMixedSelection();
    await screen.findByText(`Move folder ${sub.name} to ${name}`);
    const created = await findGroup(name);
    fireEvent.click(findLastButton("Cancel"));
    await expectGroupGone(created.key);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(
      await retrieveChildGroupKeys(client, group.resourceID(container.key)),
    ).toEqual([sub.key]);
    expect(await channelKeysIn(container)).toEqual([ch.key]);
  });

  it("should keep the moved groups when the user cancels the move of the channels", async () => {
    const { container, sub, ch, name } = await groupMixedSelection();
    await screen.findByText(`Move folder ${sub.name} to ${name}`);
    await waitFor(() =>
      expect(findLastButton("Move").getAttribute("aria-disabled")).toBeNull(),
    );
    fireEvent.click(findLastButton("Move"));
    await screen.findByText(`Move channel ${ch.name} to ${name}`);
    const created = await findGroup(name);
    fireEvent.click(findLastButton("Cancel"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await expectGrouped(created.key, [sub]);
    expect(await channelKeysIn(container)).toEqual([ch.key]);
  });
});
