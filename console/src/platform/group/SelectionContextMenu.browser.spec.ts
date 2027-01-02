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
  log,
  ni,
  NotFoundError,
  opcua,
  rack,
  type resource,
  schematic,
  type Synnax,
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

const setupMixedSelection = async (as: Synnax = client): Promise<MixedSelection> => {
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
    await screen.findByText("Move to new folder");
    await screen.findByText("Reload Console");
  });

  it("should withhold delete from a selection with a type that has no delete", async () => {
    await setupMixedSelection();
    await screen.findByText("Reload Console");
    await expectAlways(() => expect(screen.queryByText("Delete")).toBeNull());
  });

  it("should group the mixed selection under a new group when the group item is clicked", async () => {
    const { child, ch } = await setupMixedSelection();
    fireEvent.click(await screen.findByText("Move to new folder"));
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
    expect(screen.queryByText("Move to new folder")).toBeNull();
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
    expect(screen.queryByText("Move to new folder")).toBeNull();
  });

  it("should offer grouping to an engineer", async () => {
    await setupMixedSelection(await roles.get("Engineer"));
    expect(await screen.findByText("Move to new folder")).toBeTruthy();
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
    expect(await screen.findByText("Move to new folder")).toBeTruthy();
  });

  it("should withhold grouping from a selection with an NI device", async () => {
    await renderMenu([ni.device.resourceID("d"), opcua.server.resourceID("s")]);
    await screen.findByText("Reload Console");
    await expectAlways(() =>
      expect(screen.queryByText("Move to new folder")).toBeNull(),
    );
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
    log: Tree.createItem({
      typeName: "Log",
      delete: async ({ client, keys }) => await client.logs.delete(keys),
    }),
  };

  const createVisualizations = async () => {
    const proj = await client.projects.create({ name: uniqueName("project") });
    const schem = await client.schematics.create({
      project: proj.key,
      name: uniqueName("schematic"),
    });
    const lg = await client.logs.create({ project: proj.key, name: uniqueName("log") });
    return { schem, lg };
  };

  const renderMenu = async (items: Tree.Items, as: Synnax = client) => {
    const { schem, lg } = await createVisualizations();
    const reports: Report[] = [];
    const { mixed } = Group.TREE_CONTEXT_MENUS;
    assertDefined(mixed);
    await renderTreeContextMenu(mixed, {
      client: as,
      resources: [
        createResource(schematic.resourceID(schem.key), schem.name),
        createResource(log.resourceID(lg.key), lg.name),
      ],
      items,
      baseOverrides: {
        handleError: (error, heading) => {
          if (typeof error === "function") void error();
          else reports.push({ error, heading });
        },
      },
    });
    return { schem, lg, reports };
  };

  const confirmDelete = async (): Promise<void> => {
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText("Are you sure you want to delete 2 resources?");
    await screen.findByText("1 schematic, 1 log. This action cannot be undone.");
    await act(async () => {
      fireEvent.click(findModalButton("Delete"));
    });
  };

  it("should delete each resource of a mixed-type selection after one prompt", async () => {
    const { schem, lg } = await renderMenu(ITEMS);
    await confirmDelete();
    await waitFor(async () => {
      await expect(client.schematics.retrieve(schem.key)).rejects.toThrow(
        NotFoundError,
      );
      await expect(client.logs.retrieve(lg.key)).rejects.toThrow(NotFoundError);
    });
  });

  it("should report the types that failed to delete as one status", async () => {
    const { schem, reports } = await renderMenu({
      ...ITEMS,
      log: Tree.createItem({
        typeName: "Log",
        delete: async () => {
          throw new Error("refused");
        },
      }),
    });
    await confirmDelete();
    await waitFor(() => expect(reports).toHaveLength(1));
    expect(reports[0].heading).toBe("Failed to delete 1 log");
    expect(reports[0].error).toEqual(new Error("refused"));
    await expect(client.schematics.retrieve(schem.key)).rejects.toThrow(NotFoundError);
  });

  it("should list each failed type in one status when several fail", async () => {
    const refuse = (typeName: string, message: string) =>
      Tree.createItem({
        typeName,
        delete: async () => {
          throw new Error(message);
        },
      });
    const { reports } = await renderMenu({
      schematic: refuse("Schematic", "locked"),
      log: refuse("Log", "refused"),
    });
    await confirmDelete();
    await waitFor(() => expect(reports).toHaveLength(1));
    expect(reports[0].heading).toBe("Failed to delete 1 schematic, 1 log");
    const { message, cause } = reports[0].error as Error;
    expect(message).toBe("1 schematic: locked\n1 log: refused");
    expect(cause).toEqual([new Error("locked"), new Error("refused")]);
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
