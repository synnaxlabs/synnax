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
  group,
  NotFoundError,
  project,
  type resource,
  schematic,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { assertDefined, expectAlways, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/feature/channel";
import { Group } from "@/feature/group";
import { LinePlot } from "@/feature/lineplot";
import { Schematic } from "@/feature/schematic";
import { Group as PlatformGroup } from "@/platform/group";
import { Tree } from "@/platform/tree";
import {
  createResource,
  findModalButton,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";
import { createTestClientWithGrants } from "@/testutil";

const client = createTestClient();

const Item = Group.createTreeItems([
  Schematic.GROUP_MEMBER,
  LinePlot.GROUP_MEMBER,
]).group;

const ITEMS: Tree.Items = {
  group: Item,
  ...Schematic.TREE_ITEMS,
  ...LinePlot.TREE_ITEMS,
};

interface Report {
  error: unknown;
  heading: unknown;
}

const createProject = async () =>
  await client.projects.create({ name: uniqueName("project") });

const createGroup = async (parent: resource.ID) =>
  await client.groups.create({ parent, name: uniqueName("group") });

const createSchematic = async (proj: project.Project, g: group.Group) => {
  const s = await client.schematics.create({
    project: proj.key,
    name: uniqueName("schematic"),
  });
  await client.schematics.setGroup(s.key, g.key);
  return s;
};

const createLinePlot = async (proj: project.Project, g: group.Group) => {
  const p = await client.linePlots.create({ project: proj.key, name: uniqueName("p") });
  await client.linePlots.setGroup(p.key, g.key);
  return p;
};

const groupResource = (g: group.Group) =>
  createResource(group.resourceID(g.key), g.name);

interface RenderMenuOptions {
  items?: Tree.Items;
  as?: Client;
  rootID?: resource.ID;
  parentID?: resource.ID | null;
  resources?: Tree.Resource[];
  /** The folders that show open and with nothing in them. */
  empty?: group.Group[];
  menu?: Tree.ContextMenu;
}

const renderMenu = async (
  proj: project.Project,
  g: group.Group,
  {
    items = ITEMS,
    as = client,
    rootID = project.resourceID(proj.key),
    parentID,
    resources = [groupResource(g)],
    empty = [],
    menu = Item.ContextMenu,
  }: RenderMenuOptions = {},
) => {
  const reports: Report[] = [];
  assertDefined(menu);
  await renderTreeContextMenu(menu, {
    client: as,
    resources,
    rootID,
    parentID,
    items,
    stateOverrides: {
      nodes: resources.map(({ key, id }) => ({
        key,
        children: empty.some((g) => g.key === id.key) ? [] : undefined,
      })),
    },
    baseOverrides: {
      handleError: (error, heading) => {
        if (typeof error !== "function") {
          reports.push({ error, heading });
          return;
        }
        Promise.resolve(error()).catch((e: unknown) =>
          reports.push({ error: e, heading }),
        );
      },
    },
  });
  return reports;
};

const confirmDelete = async (g: group.Group, counts: string): Promise<void> => {
  fireEvent.click(await screen.findByText("Delete"));
  await screen.findByText(`Are you sure you want to delete ${g.name}?`);
  await screen.findByText(`${counts}. This action cannot be undone.`);
  await act(async () => {
    fireEvent.click(findModalButton("Delete"));
  });
};

const expectGroupGone = async (key: group.Key) =>
  await waitFor(async () =>
    expect(await client.groups.retrieve({ key: [key] })).toEqual([]),
  );

const readDeleteLabels = (): (string | null)[] =>
  screen.queryAllByText(/^Delete( folders? only)?$/).map((e) => e.textContent);

const expectDeleteLabels = async (labels: string[]): Promise<void> => {
  await waitFor(() => expect(readDeleteLabels()).toEqual(labels));
  await expectAlways(() => expect(readDeleteLabels()).toEqual(labels));
};

describe("the delete items of the folder menu", () => {
  it("should offer one Delete, which deletes an open, empty folder", async () => {
    const proj = await createProject();
    const g = await createGroup(project.resourceID(proj.key));
    await renderMenu(proj, g, { empty: [g] });
    await expectDeleteLabels(["Delete"]);
    fireEvent.click(screen.getByText("Delete"));
    await expectGroupGone(g.key);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("should offer both deletes for a folder that holds a resource", async () => {
    const proj = await createProject();
    const g = await createGroup(project.resourceID(proj.key));
    await createSchematic(proj, g);
    await renderMenu(proj, g);
    await expectDeleteLabels(["Delete folder only", "Delete"]);
  });

  it("should offer both deletes for an empty folder and a full one", async () => {
    const proj = await createProject();
    const a = await createGroup(project.resourceID(proj.key));
    const b = await createGroup(project.resourceID(proj.key));
    await createSchematic(proj, b);
    await renderMenu(proj, a, {
      resources: [groupResource(a), groupResource(b)],
      empty: [a],
    });
    await expectDeleteLabels(["Delete folders only", "Delete"]);
  });

  it("should offer only Delete for folders under different parents", async () => {
    const proj = await createProject();
    const a = await createGroup(project.resourceID(proj.key));
    const b = await createGroup(
      group.resourceID((await createGroup(project.resourceID(proj.key))).key),
    );
    const s = await createSchematic(proj, b);
    await renderMenu(proj, a, {
      resources: [groupResource(a), groupResource(b)],
      parentID: null,
    });
    await expectDeleteLabels(["Delete"]);
    fireEvent.click(screen.getByText("Delete"));
    await screen.findByText("Are you sure you want to delete 2 resources?");
    await screen.findByText("2 folders, 1 schematic. This action cannot be undone.");
    await act(async () => {
      fireEvent.click(findModalButton("Delete"));
    });
    await expectGroupGone(a.key);
    await expectGroupGone(b.key);
    await expect(client.schematics.retrieve(s.key)).rejects.toThrow(NotFoundError);
  });

  it.each([
    { state: "closed", open: false, label: "Delete folder only" },
    { state: "open, empty", open: true, label: "Delete" },
  ])("should offer one delete for a $state channel folder", async ({ open, label }) => {
    const g = await client.groups.create({ scope: "channel", name: uniqueName("g") });
    const ChannelItem = Group.createTreeItems([Channel.GROUP_MEMBER]).group;
    await renderMenu(await createProject(), g, {
      menu: ChannelItem.ContextMenu,
      rootID: channel.TYPE_RESOURCE_ID,
      items: { group: ChannelItem, ...Channel.TREE_ITEMS },
      empty: open ? [g] : [],
    });
    await expectDeleteLabels([label]);
  });
});

describe("deleting a group", () => {
  it("should delete an empty group with no prompt", async () => {
    const proj = await createProject();
    const g = await createGroup(project.resourceID(proj.key));
    await renderMenu(proj, g);
    fireEvent.click(await screen.findByText("Delete"));
    await expectGroupGone(g.key);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("should prompt for a group that holds only an empty group", async () => {
    const proj = await createProject();
    const outer = await createGroup(project.resourceID(proj.key));
    const inner = await createGroup(group.resourceID(outer.key));
    await renderMenu(proj, outer);
    await confirmDelete(outer, "2 folders");
    await expectGroupGone(outer.key);
    await expectGroupGone(inner.key);
  });

  it("should delete a group and each resource in it", async () => {
    const proj = await createProject();
    const g = await createGroup(project.resourceID(proj.key));
    const s = await createSchematic(proj, g);
    const p = await createLinePlot(proj, g);
    await renderMenu(proj, g);
    await confirmDelete(g, "1 folder, 1 schematic, 1 line plot");
    await expectGroupGone(g.key);
    await expect(client.schematics.retrieve(s.key)).rejects.toThrow(NotFoundError);
    await expect(client.linePlots.retrieve(p.key)).rejects.toThrow(NotFoundError);
  });

  it("should delete the groups nested in a group and their resources", async () => {
    const proj = await createProject();
    const outer = await createGroup(project.resourceID(proj.key));
    const inner = await createGroup(group.resourceID(outer.key));
    const s = await createSchematic(proj, outer);
    const p = await createLinePlot(proj, inner);
    await renderMenu(proj, outer);
    await confirmDelete(outer, "2 folders, 1 schematic, 1 line plot");
    await expectGroupGone(outer.key);
    await expectGroupGone(inner.key);
    await expect(client.schematics.retrieve(s.key)).rejects.toThrow(NotFoundError);
    await expect(client.linePlots.retrieve(p.key)).rejects.toThrow(NotFoundError);
  });

  it("should keep the group and the failed resource when a resource fails", async () => {
    const proj = await createProject();
    const g = await createGroup(project.resourceID(proj.key));
    const s = await createSchematic(proj, g);
    const p = await createLinePlot(proj, g);
    const reports = await renderMenu(proj, g, {
      items: {
        ...ITEMS,
        schematic: Tree.createItem({
          typeName: "Schematic",
          delete: async () => {
            throw new Error("refused");
          },
        }),
      },
    });
    await confirmDelete(g, "1 folder, 1 schematic, 1 line plot");
    await waitFor(() => expect(reports).toHaveLength(1));
    expect(reports[0].heading).toBe("Failed to delete 1 schematic");
    expect(reports[0].error).toEqual(new Error("refused"));
    await expect(client.linePlots.retrieve(p.key)).rejects.toThrow(NotFoundError);
    expect((await client.schematics.retrieve(s.key)).key).toBe(s.key);
    expect(
      (await client.groups.retrieve({ key: [g.key] })).map(({ key }) => key),
    ).toEqual([g.key]);
  });

  it("should not offer delete for a group that holds a type with no delete", async () => {
    const proj = await createProject();
    const g = await createGroup(project.resourceID(proj.key));
    await createSchematic(proj, g);
    await renderMenu(proj, g, {
      items: { ...ITEMS, schematic: Tree.createItem({ typeName: "Schematic" }) },
    });
    expect(await screen.findByText("Delete folder only")).toBeTruthy();
    await expectAlways(() => expect(screen.queryByText("Delete")).toBeNull());
  });

  it("should count a selected resource inside a selected group once", async () => {
    const proj = await createProject();
    const g = await createGroup(project.resourceID(proj.key));
    const s = await createSchematic(proj, g);
    const { mixed } = PlatformGroup.TREE_CONTEXT_MENUS;
    await renderMenu(proj, g, {
      menu: mixed,
      resources: [
        groupResource(g),
        createResource(schematic.resourceID(s.key), s.name),
      ],
    });
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText("Are you sure you want to delete 2 resources?");
    await screen.findByText("1 folder, 1 schematic. This action cannot be undone.");
    await act(async () => {
      fireEvent.click(findModalButton("Delete"));
    });
    await expectGroupGone(g.key);
    await expect(client.schematics.retrieve(s.key)).rejects.toThrow(NotFoundError);
  });

  it("should not offer delete to a user who cannot delete a resource inside", async () => {
    const proj = await createProject();
    const g = await createGroup(project.resourceID(proj.key));
    await createSchematic(proj, g);
    const as = await createTestClientWithGrants(client, {
      retrieve: [
        group.TYPE_RESOURCE_ID,
        schematic.TYPE_RESOURCE_ID,
        project.TYPE_RESOURCE_ID,
      ],
      delete: [group.TYPE_RESOURCE_ID],
    });
    await renderMenu(proj, g, { as });
    expect(await screen.findByText("Delete folder only")).toBeTruthy();
    await expectAlways(() => expect(screen.queryByText("Delete")).toBeNull());
  });

  it("should not offer delete for a channel group with channels", async () => {
    const g = await client.groups.create({ scope: "channel", name: uniqueName("g") });
    await client.channels.create({
      name: uniqueName("ch"),
      dataType: DataType.FLOAT32,
      virtual: true,
      group: g.key,
    });
    const ChannelItem = Group.createTreeItems([Channel.GROUP_MEMBER]).group;
    await renderMenu(await createProject(), g, {
      menu: ChannelItem.ContextMenu,
      rootID: channel.TYPE_RESOURCE_ID,
      items: { group: ChannelItem, ...Channel.TREE_ITEMS },
    });
    expect(await screen.findByText("Delete folder only")).toBeTruthy();
    await expectAlways(() => expect(screen.queryByText("Delete")).toBeNull());
  });

  it("should keep a resource moved out of the group while the prompt is open", async () => {
    const proj = await createProject();
    const g = await createGroup(project.resourceID(proj.key));
    const s = await createSchematic(proj, g);
    const reports = await renderMenu(proj, g);
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText("1 folder, 1 schematic. This action cannot be undone.");
    await client.schematics.setGroup(s.key, null);
    await act(async () => {
      fireEvent.click(findModalButton("Delete"));
    });
    await waitFor(() => expect(reports).toHaveLength(1));
    expect(reports[0].heading).toBe("Failed to delete resources");
    expect((await client.schematics.retrieve(s.key)).key).toBe(s.key);
    expect(
      (await client.groups.retrieve({ key: [g.key] })).map(({ key }) => key),
    ).toEqual([g.key]);
  });
});
