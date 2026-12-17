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
  ethercat,
  group,
  label,
  lineplot,
  ni,
  NotFoundError,
  opcua,
  rack,
  type resource,
  schematic,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { assertDefined, expectAlways, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import { Tree } from "@/platform/tree";
import {
  createResource,
  createScopeTree,
  findModalButton,
  getTreeRow,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";
import {
  awaitTextEditingElement,
  commitTextEdit,
  createTestClientWithGrants,
} from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

interface MixedSelection {
  child: group.Group;
  ch: channel.Channel;
}

const setupMixedSelection = async (as: Client = client): Promise<MixedSelection> => {
  const container = await client.groups.create({
    scope: "channel",
    name: uniqueName("container"),
  });
  const child = await client.groups.create({
    parent: group.resourceID(container.key),
    name: uniqueName("child"),
  });
  const ch = await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.FLOAT32,
    virtual: true,
    group: container.key,
  });
  await renderLiveTree({
    client: as,
    projectClient: client,
    root: channel.TYPE_RESOURCE_ID,
    contextMenus: Group.TREE_CONTEXT_MENUS,
    ...createScopeTree(container.key),
  });
  await screen.findByText(child.name);
  await screen.findByText(ch.name);
  fireEvent.click(getTreeRow(child.name));
  fireEvent.click(getTreeRow(ch.name), { ctrlKey: true });
  fireEvent.contextMenu(getTreeRow(ch.name));
  return { child, ch };
};

describe("Group.SelectionContextMenu", () => {
  it("should offer grouping and reload for a mixed-type selection", async () => {
    await setupMixedSelection();
    await screen.findByText("Group selection");
    await screen.findByText("Reload Console");
  });

  it("should withhold delete from a selection with a type that has no delete", async () => {
    await setupMixedSelection();
    await screen.findByText("Reload Console");
    expect(screen.queryByText("Delete")).toBeNull();
  });

  it("should group the mixed selection under a new group when the group item is clicked", async () => {
    const { child, ch } = await setupMixedSelection();
    fireEvent.click(await screen.findByText("Group selection"));
    const editable = await awaitTextEditingElement();
    const name = uniqueName("grp");
    await act(async () => {
      commitTextEdit(editable, name);
    });
    const created = await waitFor(async () => {
      const [found] = await client.groups.retrieve({ searchTerm: name });
      if (found?.name !== name) throw new Error(`group ${name} not created`);
      return found;
    });
    expect(created.scope).toBe("channel");
    expect(created.parent).toBeUndefined();
    // In the channel tree, the selection moves into the group once the Core creates it.
    await waitFor(async () =>
      expect((await client.groups.retrieve({ key: child.key })).parent).toEqual(
        group.resourceID(created.key),
      ),
    );
    await waitFor(async () =>
      expect((await client.channels.retrieve(ch.key)).group).toBe(created.key),
    );
  });
});

describe("Group.SelectionContextMenu permissions", () => {
  it("should withhold grouping from a viewer", async () => {
    await setupMixedSelection(await roles.get("Viewer"));
    await screen.findByText("Reload Console");
    expect(screen.queryByText("Group selection")).toBeNull();
  });

  it("should withhold grouping from a subject who cannot create groups", async () => {
    const writer = await createTestClientWithGrants(client, {
      retrieve: [
        group.TYPE_RESOURCE_ID,
        channel.TYPE_RESOURCE_ID,
        label.TYPE_RESOURCE_ID,
      ],
      update: [group.TYPE_RESOURCE_ID, channel.TYPE_RESOURCE_ID],
    });
    await setupMixedSelection(writer);
    await screen.findByText("Reload Console");
    expect(screen.queryByText("Group selection")).toBeNull();
  });

  it("should offer grouping to an engineer", async () => {
    await setupMixedSelection(await roles.get("Engineer"));
    expect(await screen.findByText("Group selection")).toBeTruthy();
  });
});

describe("Group.SelectionContextMenu with typed devices", () => {
  const renderMenu = async (ids: resource.ID[]) => {
    const { mixed } = Group.TREE_CONTEXT_MENUS;
    assertDefined(mixed);
    await renderTreeContextMenu(mixed, {
      client,
      resources: ids.map((id) => createResource(id, id.key)),
      rootID: Device.SCOPE_RESOURCE_ID,
      parentID: rack.resourceID(1),
    });
  };

  it("should offer grouping for typed devices on a rack", async () => {
    await renderMenu([ethercat.master.resourceID("m"), opcua.server.resourceID("s")]);
    expect(await screen.findByText("Group selection")).toBeTruthy();
  });

  it("should withhold grouping from a selection with an NI device", async () => {
    await renderMenu([ni.device.resourceID("d"), opcua.server.resourceID("s")]);
    await screen.findByText("Reload Console");
    await expectAlways(() => expect(screen.queryByText("Group selection")).toBeNull());
  });
});

describe("Group.SelectionContextMenu delete", () => {
  interface Report {
    error: unknown;
    heading: unknown;
  }

  const ITEMS: Tree.Items = {
    schematic: Tree.createItem({
      typeName: "Schematic",
      delete: async ({ client, keys }) => await client.schematics.delete(keys),
    }),
    lineplot: Tree.createItem({
      typeName: "Line plot",
      delete: async ({ client, keys }) => await client.lineplots.delete(keys),
    }),
  };

  const createVisualizations = async () => {
    const proj = await client.projects.create({ name: uniqueName("project") });
    const schem = await client.schematics.create({
      project: proj.key,
      name: uniqueName("schematic"),
    });
    const plot = await client.lineplots.create({
      project: proj.key,
      name: uniqueName("plot"),
    });
    return { schem, plot };
  };

  const renderMenu = async (items: Tree.Items, as: Client = client) => {
    const { schem, plot } = await createVisualizations();
    const reports: Report[] = [];
    const { mixed } = Group.TREE_CONTEXT_MENUS;
    assertDefined(mixed);
    await renderTreeContextMenu(mixed, {
      client: as,
      resources: [
        createResource(schematic.resourceID(schem.key), schem.name),
        createResource(lineplot.resourceID(plot.key), plot.name),
      ],
      items,
      baseOverrides: {
        handleError: (error, heading) => {
          if (typeof error === "function") void error();
          else reports.push({ error, heading });
        },
      },
    });
    return { schem, plot, reports };
  };

  const confirmDelete = async (): Promise<void> => {
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText("Are you sure you want to delete 2 resources?");
    await screen.findByText("1 schematic, 1 line plot. This action cannot be undone.");
    await act(async () => {
      fireEvent.click(findModalButton("Delete"));
    });
  };

  it("should delete each resource of a mixed-type selection after one prompt", async () => {
    const { schem, plot } = await renderMenu(ITEMS);
    await confirmDelete();
    await waitFor(async () => {
      await expect(client.schematics.retrieve(schem.key)).rejects.toThrow(
        NotFoundError,
      );
      await expect(client.lineplots.retrieve(plot.key)).rejects.toThrow(NotFoundError);
    });
  });

  it("should report the types that failed to delete as one status", async () => {
    const { schem, reports } = await renderMenu({
      ...ITEMS,
      lineplot: Tree.createItem({
        typeName: "Line plot",
        delete: async () => {
          throw new Error("refused");
        },
      }),
    });
    await confirmDelete();
    await waitFor(() => expect(reports).toHaveLength(1));
    expect(reports[0].heading).toBe("Failed to delete 1 line plot");
    expect((reports[0].error as Error).message).toBe("1 line plot: refused");
    await expect(client.schematics.retrieve(schem.key)).rejects.toThrow(NotFoundError);
  });

  it("should keep the resources when the prompt is cancelled", async () => {
    const { schem } = await renderMenu(ITEMS);
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText("Are you sure you want to delete 2 resources?");
    await act(async () => {
      fireEvent.click(findModalButton("Cancel"));
    });
    expect((await client.schematics.retrieve(schem.key)).key).toBe(schem.key);
  });

  it("should withhold delete from a viewer", async () => {
    await renderMenu(ITEMS, await roles.get("Viewer"));
    await screen.findByText("Reload Console");
    await expectAlways(() => expect(screen.queryByText("Delete")).toBeNull());
  });
});
