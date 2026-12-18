// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, NotFoundError, project, type resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { assertDefined, expectAlways, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Group } from "@/feature/group";
import { LinePlot } from "@/feature/lineplot";
import { Panel } from "@/feature/panel";
import { Schematic } from "@/feature/schematic";
import { Tree } from "@/platform/tree";
import {
  createResource,
  findModalButton,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";

const client = createTestClient();

const Item = Group.createTreeItems([
  Schematic.GROUP_MEMBER,
  LinePlot.GROUP_MEMBER,
  Panel.GROUP_MEMBER,
]).group;

const ITEMS: Tree.Items = {
  group: Item,
  ...Schematic.TREE_ITEMS,
  ...LinePlot.TREE_ITEMS,
  ...Panel.TREE_ITEMS,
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
  const p = await client.lineplots.create({ project: proj.key, name: uniqueName("p") });
  await client.lineplots.setGroup(p.key, g.key);
  return p;
};

const renderMenu = async (
  proj: project.Project,
  g: group.Group,
  items: Tree.Items = ITEMS,
) => {
  const reports: Report[] = [];
  assertDefined(Item.ContextMenu);
  await renderTreeContextMenu(Item.ContextMenu, {
    client,
    resources: [createResource(group.resourceID(g.key), g.name)],
    rootID: project.resourceID(proj.key),
    items,
    baseOverrides: {
      handleError: (error, heading) => {
        if (typeof error === "function") void error();
        else reports.push({ error, heading });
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
    await confirmDelete(outer, "2 groups");
    await expectGroupGone(outer.key);
    await expectGroupGone(inner.key);
  });

  it("should delete a group and each resource in it", async () => {
    const proj = await createProject();
    const g = await createGroup(project.resourceID(proj.key));
    const s = await createSchematic(proj, g);
    const p = await createLinePlot(proj, g);
    await renderMenu(proj, g);
    await confirmDelete(g, "1 group, 1 schematic, 1 line plot");
    await expectGroupGone(g.key);
    await expect(client.schematics.retrieve(s.key)).rejects.toThrow(NotFoundError);
    await expect(client.lineplots.retrieve(p.key)).rejects.toThrow(NotFoundError);
  });

  it("should delete the groups nested in a group and their resources", async () => {
    const proj = await createProject();
    const outer = await createGroup(project.resourceID(proj.key));
    const inner = await createGroup(group.resourceID(outer.key));
    const s = await createSchematic(proj, outer);
    const p = await createLinePlot(proj, inner);
    await renderMenu(proj, outer);
    await confirmDelete(outer, "2 groups, 1 schematic, 1 line plot");
    await expectGroupGone(outer.key);
    await expectGroupGone(inner.key);
    await expect(client.schematics.retrieve(s.key)).rejects.toThrow(NotFoundError);
    await expect(client.lineplots.retrieve(p.key)).rejects.toThrow(NotFoundError);
  });

  it("should keep the group and the failed resource when a resource fails", async () => {
    const proj = await createProject();
    const g = await createGroup(project.resourceID(proj.key));
    const s = await createSchematic(proj, g);
    const p = await createLinePlot(proj, g);
    const reports = await renderMenu(proj, g, {
      ...ITEMS,
      schematic: Tree.createItem({
        typeName: "Schematic",
        delete: async () => {
          throw new Error("refused");
        },
      }),
    });
    await confirmDelete(g, "1 group, 1 schematic, 1 line plot");
    await waitFor(() => expect(reports).toHaveLength(1));
    expect(reports[0].heading).toBe("Failed to delete 1 schematic");
    expect(reports[0].error).toEqual(new Error("refused"));
    await expect(client.lineplots.retrieve(p.key)).rejects.toThrow(NotFoundError);
    expect((await client.schematics.retrieve(s.key)).key).toBe(s.key);
    expect(
      (await client.groups.retrieve({ key: [g.key] })).map(({ key }) => key),
    ).toEqual([g.key]);
  });

  it("should not offer delete for a group that holds a type with no delete", async () => {
    const proj = await createProject();
    const g = await createGroup(project.resourceID(proj.key));
    const pan = await client.panels.create({
      key: uuid.create(),
      name: uniqueName("panel"),
      project: proj.key,
      root: { variant: "leaf", tabs: [] },
    });
    await client.panels.setGroup(pan.key, g.key);
    await renderMenu(proj, g);
    expect(await screen.findByText("Ungroup")).toBeTruthy();
    await expectAlways(() => expect(screen.queryByText("Delete")).toBeNull());
  });
});
