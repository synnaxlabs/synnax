// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType, group, project, rack, resource } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import type { Haul } from "@synnaxlabs/lyra/haul";
import { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/feature/channel";
import { Group } from "@/feature/group";
import { NI } from "@/feature/ni";
import { Rack } from "@/feature/rack";
import { searchChooser } from "@/platform/channel/testutil";
import { Device } from "@/platform/device";
import { findDownloadDialog } from "@/platform/framer/testutil";
import { Group as PlatformGroup } from "@/platform/group";
import { Tree } from "@/platform/tree";
import {
  createResource,
  createScopeTree,
  findTreeRow,
  itemName,
  renderLiveTree,
  renderTreeContextMenu,
  retrieveChildGroupKeys,
  searchTree,
} from "@/platform/tree/testutil";
import {
  awaitTextEditingElement,
  commitTextEdit,
  MONACO_TIMEOUT,
  uniqueToken,
} from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const Item = Group.createTreeItems([Channel.GROUP_MEMBER]).group;

const createGroup = async (parent?: group.Key) =>
  await client.groups.create({
    ...(parent == null ? { scope: "channel" } : { parent: group.resourceID(parent) }),
    name: uniqueName("group"),
  });

const createChannel = async (g: group.Key) =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.FLOAT32,
    virtual: true,
    group: g,
  });

const groupResource = (g: group.Group) =>
  createResource(group.resourceID(g.key), g.name);

const nodeKey = (g: group.Group) => resource.idToString(group.resourceID(g.key));

describe("group tree item", () => {
  it("should accept groups and the member types of its scope, and haul its own id", () => {
    const source: Haul.Item = { key: "tree", type: PTree.HAUL_TYPE };
    const res = groupResource({
      key: uuid.create(),
      handle: "g",
      name: "g",
      scope: "channel",
    });
    const root = channel.TYPE_RESOURCE_ID;
    const canDrop = (key: string): boolean =>
      Item.canDrop({
        source,
        items: [PTree.createHaulItem(key)],
        root,
        destination: res,
        ancestors: [root],
        moved: [{ id: resource.parseID(key), name: key, ancestors: [root] }],
      });
    expect(canDrop(`group:${uuid.create()}`)).toBe(true);
    expect(canDrop("channel:1")).toBe(true);
    expect(canDrop("device:d1")).toBe(false);
    expect(Item.haulItems(res, client)).toEqual([res.id]);
  });

  it("should refuse a rack into a group under a rack", () => {
    const root = Device.SCOPE_RESOURCE_ID;
    const DeviceItem = Group.createTreeItems([Rack.GROUP_MEMBER]).group;
    const canDrop = (ancestors: resource.ID[]): boolean =>
      DeviceItem.canDrop({
        source: { key: "tree", type: PTree.HAUL_TYPE },
        items: [PTree.createHaulItem("rack:2")],
        root,
        destination: createResource(group.resourceID("g"), "g"),
        ancestors,
        moved: [{ id: rack.resourceID(2), name: "rack", ancestors: [root] }],
      });
    expect(canDrop([root])).toBe(true);
    expect(canDrop([rack.resourceID(1), root])).toBe(false);
  });

  it("should offer Reload Console", async () => {
    const g = await createGroup();
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(g)],
    });
    expect(await screen.findByText("Reload Console")).toBeTruthy();
  });

  it("should offer to create a channel and a calculated channel in a channel folder", async () => {
    const g = await createGroup();
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(g)],
    });
    expect(await screen.findByText("Create channel")).toBeTruthy();
    expect(screen.getByText("Create calculated channel")).toBeTruthy();
  });

  it("should open the channel dialog in the folder from the folder's menu", async () => {
    const g = await createGroup();
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(g)],
    });
    fireEvent.click(await screen.findByText("Create channel"));
    await screen.findByPlaceholderText("Channel name");
    expect(await screen.findByText(g.name)).toBeTruthy();
  });

  it(
    "should open the calculated channel dialog in the folder from the folder's menu",
    { timeout: MONACO_TIMEOUT },
    async () => {
      const g = await createGroup();
      assertDefined(Item.ContextMenu);
      await renderTreeContextMenu(Item.ContextMenu, {
        client,
        resources: [groupResource(g)],
      });
      const item = await screen.findByText("Create calculated channel");
      // The dialog suspends until Monaco loads, so the click needs an awaited act.
      await act(async () => {
        fireEvent.click(item);
      });
      expect(
        await screen.findByText(g.name, undefined, { timeout: MONACO_TIMEOUT }),
      ).toBeTruthy();
    },
  );

  it("should not offer to create a channel to a user who cannot create one", async () => {
    const g = await createGroup();
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client: await roles.get("Viewer"),
      resources: [groupResource(g)],
    });
    expect(await screen.findByText("Reload Console")).toBeTruthy();
    expect(screen.queryByText("Create channel")).toBeNull();
    expect(screen.queryByText("Create calculated channel")).toBeNull();
  });

  it("should open the delete dialog on every channel of the selected folders", async () => {
    const [outer, other] = await Promise.all([createGroup(), createGroup()]);
    const inner = await createGroup(outer.key);
    await client.channels.create(
      [outer, inner, other].map(({ key }) => ({
        name: uniqueName("stored"),
        dataType: DataType.FLOAT32,
        group: key,
      })),
    );
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(outer), groupResource(other)],
    });
    fireEvent.click(await screen.findByText("Delete data"));
    expect(await screen.findByText("3 selected")).toBeTruthy();
  });

  it("should open the download dialog on every channel in the folder that a file can hold", async () => {
    const [outer, other] = await Promise.all([createGroup(), createGroup()]);
    const inner = await createGroup(outer.key);
    const prefix = uniqueName("dl");
    const [top, nested, apart] = await client.channels.create([
      { name: `${prefix}_top`, dataType: DataType.FLOAT32, group: outer.key },
      { name: `${prefix}_nested`, dataType: DataType.FLOAT32, group: inner.key },
      { name: `${prefix}_apart`, dataType: DataType.FLOAT32, group: other.key },
      { name: `${prefix}_video`, dataType: DataType.VIDEO, group: outer.key },
    ]);
    const { output } = await client.calculations.create({
      name: `${prefix}_calculated`,
      expression: "return 1",
      group: inner.key,
    });
    const calculated = await client.channels.retrieve(output);
    await createChannel(outer.key);
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(outer)],
    });
    fireEvent.click(await screen.findByText("Download data"));
    await findDownloadDialog();
    expect(await screen.findByText("3 selected")).toBeTruthy();
    await searchChooser(prefix);
    const isChecked = async ({ name }: channel.Channel): Promise<boolean> =>
      (
        await screen.findByRole<HTMLInputElement>("checkbox", {
          name: new RegExp(`${name}$`),
        })
      ).checked;
    expect(await isChecked(top)).toBe(true);
    expect(await isChecked(nested)).toBe(true);
    expect(await isChecked(calculated)).toBe(true);
    expect(await isChecked(apart)).toBe(false);
  });

  it("should open the download dialog on the channels of several folders", async () => {
    const folders = await Promise.all([createGroup(), createGroup()]);
    await client.channels.create(
      folders.map(({ key }) => ({
        name: uniqueName("stored"),
        dataType: DataType.FLOAT32,
        group: key,
      })),
    );
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: folders.map(groupResource),
    });
    fireEvent.click(await screen.findByText("Download data"));
    await findDownloadDialog();
    expect(await screen.findByText("2 selected")).toBeTruthy();
  });

  it("should open the retention rule of the folder, for all the channels in it", async () => {
    const outer = await createGroup();
    const inner = await createGroup(outer.key);
    await client.channels.create(
      [outer, inner].map(({ key }) => ({
        name: uniqueName("stored"),
        dataType: DataType.FLOAT32,
        group: key,
      })),
    );
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(outer)],
    });
    fireEvent.click(await screen.findByText("Retention rule"));
    expect(await screen.findByText("Applies to 2 channels.")).toBeTruthy();
  });

  it("should offer rename and ungroup for a closed top-level group", async () => {
    const g = await createGroup();
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(g)],
    });
    expect(await screen.findByText("Rename")).toBeTruthy();
    expect(screen.getByText("Delete folder only")).toBeTruthy();
    expect(screen.getByText("Copy as JSON")).toBeTruthy();
  });

  it("should offer ungroup for channel groups under different parents", async () => {
    const a = await createGroup();
    const b = await createGroup((await createGroup()).key);
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(a), groupResource(b)],
      parentID: null,
    });
    expect(await screen.findByText("Reload Console")).toBeTruthy();
    expect(screen.getByText("Delete folders only")).toBeTruthy();
  });

  it("should ungroup a nested group, moving its groups and members to the parent", async () => {
    const parent = await createGroup();
    const child = await createGroup(parent.key);
    const grandchild = await createGroup(child.key);
    const ch = await createChannel(child.key);
    const nodes: PTree.Node<string>[] = [
      {
        key: nodeKey(parent),
        children: [
          {
            key: nodeKey(child),
            children: [{ key: nodeKey(grandchild) }, { key: `channel:${ch.key}` }],
          },
        ],
      },
    ];
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [
        groupResource(parent),
        groupResource(child),
        groupResource(grandchild),
      ],
      selected: [group.resourceID(child.key)],
      parentID: group.resourceID(parent.key),
      stateOverrides: { nodes, expanded: [nodeKey(parent), nodeKey(child)] },
    });
    fireEvent.click(await screen.findByText("Delete folder only"));
    await waitFor(async () =>
      expect(
        await retrieveChildGroupKeys(client, group.resourceID(parent.key)),
      ).toEqual([grandchild.key]),
    );
    await waitFor(async () =>
      expect((await client.channels.retrieve(ch.key)).group).toBe(parent.key),
    );
  });

  it("should keep the groups of an ungrouped group in its project", async () => {
    const p = await client.projects.create({ name: uniqueName("project") });
    const root = project.resourceID(p.key);
    const top = await client.groups.create({ parent: root, name: uniqueName("top") });
    const inner = await createGroup(top.key);
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(top), groupResource(inner)],
      selected: [group.resourceID(top.key)],
      rootID: root,
      parentID: root,
      stateOverrides: {
        nodes: [{ key: nodeKey(top), children: [{ key: nodeKey(inner) }] }],
        expanded: [nodeKey(top)],
      },
    });
    fireEvent.click(await screen.findByText("Delete folder only"));
    await waitFor(async () =>
      expect(await retrieveChildGroupKeys(client, root)).toEqual([inner.key]),
    );
  });

  it("should move every child of an ungrouped group, not only the shown ones", async () => {
    const parent = await createGroup();
    const child = await createGroup(parent.key);
    const shown = await createGroup(child.key);
    const unshown = await createGroup(child.key);
    // A search in the groups layout shows only the matching children.
    const nodes: PTree.Node<string>[] = [
      {
        key: nodeKey(parent),
        children: [{ key: nodeKey(child), children: [{ key: nodeKey(shown) }] }],
      },
    ];
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(parent), groupResource(child), groupResource(shown)],
      selected: [group.resourceID(child.key)],
      parentID: group.resourceID(parent.key),
      stateOverrides: { nodes, expanded: [nodeKey(parent), nodeKey(child)] },
    });
    fireEvent.click(await screen.findByText("Delete folder only"));
    await waitFor(async () =>
      expect(
        (await retrieveChildGroupKeys(client, group.resourceID(parent.key))).sort(),
      ).toEqual([shown.key, unshown.key].sort()),
    );
  });

  it("should move every page of the members of an ungrouped group", async () => {
    // One past the most children that a tree list fetches at a time.
    const count = 1001;
    const parent = await createGroup();
    const child = await createGroup(parent.key);
    await client.channels.create(
      Array.from({ length: count }, () => ({
        name: uniqueName("ch"),
        dataType: DataType.FLOAT32,
        virtual: true,
        group: child.key,
      })),
    );
    const nodes: PTree.Node<string>[] = [
      { key: nodeKey(parent), children: [{ key: nodeKey(child) }] },
    ];
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(parent), groupResource(child)],
      selected: [group.resourceID(child.key)],
      parentID: group.resourceID(parent.key),
      stateOverrides: { nodes, expanded: [nodeKey(parent)] },
    });
    fireEvent.click(await screen.findByText("Delete folder only"));
    await waitFor(
      async () =>
        expect(
          await client.channels.retrieve({ where: { groups: [parent.key] } }),
        ).toHaveLength(count),
      { timeout: 10_000 },
    );
  });

  it("should ungroup a nested group shown at the top of flat search results", async () => {
    const parent = await createGroup();
    const child = await createGroup(parent.key);
    const grandchild = await createGroup(child.key);
    // Flat results show the match at the top, without its real parent.
    const nodes: PTree.Node<string>[] = [
      { key: nodeKey(child), children: [{ key: nodeKey(grandchild) }] },
    ];
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(child), groupResource(grandchild)],
      selected: [group.resourceID(child.key)],
      parentID: group.resourceID(parent.key),
      stateOverrides: { nodes, expanded: [nodeKey(child)] },
    });
    fireEvent.click(await screen.findByText("Delete folder only"));
    await waitFor(async () =>
      expect(
        await retrieveChildGroupKeys(client, group.resourceID(parent.key)),
      ).toEqual([grandchild.key]),
    );
  });

  it("should ungroup a top-level group, moving its groups and members to the top level", async () => {
    const parent = await createGroup();
    const child = await createGroup(parent.key);
    const ch = await createChannel(parent.key);
    const nodes: PTree.Node<string>[] = [
      {
        key: nodeKey(parent),
        children: [{ key: nodeKey(child) }, { key: `channel:${ch.key}` }],
      },
    ];
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(parent), groupResource(child)],
      selected: [group.resourceID(parent.key)],
      stateOverrides: { nodes, expanded: [nodeKey(parent)] },
    });
    fireEvent.click(await screen.findByText("Delete folder only"));
    await waitFor(async () =>
      expect((await client.groups.retrieve({ key: child.key })).parent).toBeUndefined(),
    );
    await waitFor(async () =>
      expect((await client.channels.retrieve(ch.key)).group).toBeUndefined(),
    );
  });

  it("should ungroup a group that holds a channel with the name of the group", async () => {
    const parent = await createGroup();
    const child = await createGroup(parent.key);
    const ch = await client.channels.create({
      name: child.name,
      dataType: DataType.FLOAT32,
      virtual: true,
      group: child.key,
    });
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(parent), groupResource(child)],
      selected: [group.resourceID(child.key)],
      parentID: group.resourceID(parent.key),
    });
    fireEvent.click(await screen.findByText("Delete folder only"));
    await waitFor(async () =>
      expect((await client.channels.retrieve(ch.key)).group).toBe(parent.key),
    );
    expect(await retrieveChildGroupKeys(client, group.resourceID(parent.key))).toEqual(
      [],
    );
  });

  it("should ungroup two groups when one holds a channel with the name of the other", async () => {
    const parent = await createGroup();
    const holder = await createGroup(parent.key);
    const other = await createGroup(parent.key);
    const ch = await client.channels.create({
      name: other.name,
      dataType: DataType.FLOAT32,
      virtual: true,
      group: holder.key,
    });
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(parent), groupResource(holder), groupResource(other)],
      selected: [group.resourceID(holder.key), group.resourceID(other.key)],
      parentID: group.resourceID(parent.key),
    });
    fireEvent.click(await screen.findByText("Delete folders only"));
    await waitFor(async () =>
      expect((await client.channels.retrieve(ch.key)).group).toBe(parent.key),
    );
    expect(await retrieveChildGroupKeys(client, group.resourceID(parent.key))).toEqual(
      [],
    );
  });

  it("should label ungroup as delete for an open, childless nested group", async () => {
    const parent = await createGroup();
    const child = await createGroup(parent.key);
    const nodes: PTree.Node<string>[] = [
      { key: nodeKey(parent), children: [{ key: nodeKey(child), children: [] }] },
    ];
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [groupResource(parent), groupResource(child)],
      selected: [group.resourceID(child.key)],
      stateOverrides: { nodes, expanded: [nodeKey(parent), nodeKey(child)] },
    });
    expect(await screen.findByText("Rename")).toBeTruthy();
    expect(screen.getByText("Delete")).toBeTruthy();
    expect(screen.queryByText("Delete folder only")).toBeNull();
  });
});

describe("a group and its child selected in flat search results", () => {
  const childKeysOf = async (key: group.Key): Promise<string[]> =>
    await retrieveChildGroupKeys(client, group.resourceID(key));

  const openMenu = async () => {
    const tok = uniqueToken();
    const root = await createGroup();
    const outer = await client.groups.create({
      parent: group.resourceID(root.key),
      name: `${tok} outer`,
    });
    const outerID = group.resourceID(outer.key);
    const inner = await client.groups.create({ parent: outerID, name: `${tok} inner` });
    const sibling = await createGroup(outer.key);
    await renderLiveTree({
      client,
      root: channel.TYPE_RESOURCE_ID,
      items: { group: Item },
      listRoot: createScopeTree(root.key).listRoot,
      search: Tree.createSearch({
        noun: "groups",
        useMatches: PlatformGroup.useMatches,
        usePlacement: PlatformGroup.usePlacement,
      }),
    });
    searchTree(tok);
    const innerRow = await findTreeRow(itemName(inner.name));
    // The inner row shows the outer name as its group, so the ID finds the outer row.
    const outerRow = document.querySelector(
      `.lyra-tree:not(.console-tree--hidden) [id="${resource.idToString(outerID)}"]`,
    );
    assertDefined(outerRow);
    fireEvent.click(innerRow);
    // A Shift-click selects without opening the group.
    fireEvent.keyDown(window, { key: "Shift", code: "ShiftLeft", shiftKey: true });
    fireEvent.click(outerRow, { shiftKey: true });
    fireEvent.keyUp(window, { key: "Shift", code: "ShiftLeft" });
    await act(async () => {
      fireEvent.contextMenu(outerRow);
    });
    return { root, outer, inner, sibling };
  };

  it("should offer to group and ungroup the selection", async () => {
    await openMenu();
    expect(await screen.findByText("Move to new folder")).toBeTruthy();
    expect(screen.getByText("Delete folders only")).toBeTruthy();
  });

  it("should move the group alone into a new group", async () => {
    const { root, outer, inner } = await openMenu();
    fireEvent.click(await screen.findByText("Move to new folder"));
    const editable = await awaitTextEditingElement();
    const name = uniqueName("grp");
    await act(async () => {
      commitTextEdit(editable, name);
    });
    let created = "";
    await waitFor(async () => {
      const groups = await client.groups.retrieve({
        parents: [group.resourceID(root.key)],
      });
      expect(groups.map((g) => g.name)).toEqual([name]);
      created = groups[0].key;
    });
    await waitFor(async () => expect(await childKeysOf(created)).toEqual([outer.key]));
    expect(await childKeysOf(outer.key)).toContain(inner.key);
  });

  it("should move what is left of the group to its parent", async () => {
    const { root, sibling } = await openMenu();
    fireEvent.click(await screen.findByText("Delete folders only"));
    await waitFor(async () =>
      expect(await childKeysOf(root.key)).toEqual([sibling.key]),
    );
  });
});

describe("permission to write the group", () => {
  it("should withhold the write actions from a viewer", async () => {
    const g = await createGroup();
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client: await roles.get("Viewer"),
      resources: [groupResource(g)],
    });
    expect(await screen.findByText("Copy as JSON")).toBeTruthy();
    expect(screen.queryByText("Create folder")).toBeNull();
    expect(screen.queryByText("Rename")).toBeNull();
    expect(screen.queryByText("Delete")).toBeNull();
  });
});

describe("ungrouping under a rack", () => {
  it("should not offer ungroup for groups under different parents", async () => {
    const r = await client.racks.create({ name: uniqueName("rack") });
    const g = await client.groups.create({
      parent: rack.resourceID(r.key),
      name: uniqueName("group"),
    });
    const DeviceItem = Group.createTreeItems([NI.Chassis.GROUP_MEMBER]).group;
    assertDefined(DeviceItem.ContextMenu);
    await renderTreeContextMenu(DeviceItem.ContextMenu, {
      client,
      resources: [groupResource(g)],
      rootID: Device.SCOPE_RESOURCE_ID,
      parentID: null,
    });
    expect(await screen.findByText("Reload Console")).toBeTruthy();
    expect(screen.queryByText(/^Delete folder/)).toBeNull();
  });

  it("should move the typed records of the group back to the rack", async () => {
    const r = await client.racks.create({ name: uniqueName("rack") });
    const g = await client.groups.create({
      parent: rack.resourceID(r.key),
      name: uniqueName("group"),
    });
    const chassis = await client.ni.chassis.create({
      rack: r.key,
      name: uniqueName("chassis"),
      resourceName: uniqueName("res"),
      model: "cDAQ-9178",
      group: g.key,
    });
    const DeviceItem = Group.createTreeItems([NI.Chassis.GROUP_MEMBER]).group;
    assertDefined(DeviceItem.ContextMenu);
    await renderTreeContextMenu(DeviceItem.ContextMenu, {
      client,
      resources: [groupResource(g)],
      rootID: Device.SCOPE_RESOURCE_ID,
      parentID: rack.resourceID(r.key),
    });
    fireEvent.click(await screen.findByText("Delete folder only"));
    await waitFor(async () =>
      expect(
        (await client.ni.chassis.retrieve({ key: chassis.key })).group,
      ).toBeUndefined(),
    );
  });
});
