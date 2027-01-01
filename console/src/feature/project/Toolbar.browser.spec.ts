// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { project } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Project } from "@/feature/project";
import { Selector } from "@/platform/selector";
import { Tree } from "@/platform/tree";
import {
  createGroupItem,
  expandTreeRow,
  findTreeRow,
  getTreeRow,
  renderToolbar,
} from "@/platform/tree/testutil";
import { Session } from "@/session";
import {
  getIconButton,
  getIconButtons,
  resolveFocusedTab,
  withSelectedProject,
} from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const createProject = async () =>
  await client.projects.create({ name: uniqueName("project") });

// The app registers the group item; here a group lists only its logs.
const GROUP_ITEM = createGroupItem({
  children: ({ client: c, id }) => [
    Tree.createSource(c.logs, { groups: [id.key] }, Tree.toResource("log")),
  ],
});

// Production mounts the toolbar inside the project guard, so a project is selected.
const renderFor = async (key: string, as = client) =>
  await renderToolbar(Project.TOOLBAR.content, {
    client: as,
    items: { ...Project.TREE_ITEMS, group: GROUP_ITEM },
    preloadedState: withSelectedProject(key),
  });

const getList = (): Element => {
  const list = document.querySelector(".lyra-tree");
  if (list == null) throw new Error("tree list not found");
  return list;
};

describe("visualizations toolbar", () => {
  it("should list only the open project's groups and loose visualizations", async () => {
    const open = await createProject();
    const other = await createProject();
    const g = await client.groups.create({
      parent: project.resourceID(open.key),
      name: uniqueName("group"),
    });
    const s = await client.schematics.create({
      project: open.key,
      name: uniqueName("schematic"),
    });
    const elsewhere = await client.linePlots.create({
      project: other.key,
      name: uniqueName("plot"),
    });
    await renderFor(open.key);
    expect(await findTreeRow(g.name)).toBeTruthy();
    expect(await findTreeRow(s.name)).toBeTruthy();
    expect(screen.queryByText(elsewhere.name)).toBeNull();
    expect(screen.queryByText(open.name)).toBeNull();
  });

  it("should list the new project's visualizations after a project switch", async () => {
    const first = await createProject();
    const second = await createProject();
    const a = await client.logs.create({ project: first.key, name: uniqueName("log") });
    const b = await client.logs.create({
      project: second.key,
      name: uniqueName("log"),
    });
    const { store } = await renderFor(first.key);
    expect(await findTreeRow(a.name)).toBeTruthy();
    act(() => {
      store.dispatch(Session.Project.select(second.key));
    });
    expect(await findTreeRow(b.name)).toBeTruthy();
    await waitFor(() => expect(screen.queryByText(a.name)).toBeNull());
  });

  it("should offer to create a visualization in an empty project", async () => {
    await renderFor((await createProject()).key);
    expect(await screen.findByText("No visualizations")).toBeTruthy();
  });

  it("should open the visualization selector from the create action", async () => {
    const { store } = await renderFor((await createProject()).key);
    await waitFor(() => getIconButton(document.body, "add"));
    fireEvent.click(getIconButton(document.body, "add"));
    const tab = await resolveFocusedTab(store, client);
    expect(tab.variant === "view" && tab.type).toBe(Selector.VISUALIZATION_TAB_TYPE);
  });

  it("should move a visualization out of its folder on a drop on empty space", async () => {
    const p = await createProject();
    const g = await client.groups.create({
      parent: project.resourceID(p.key),
      name: uniqueName("group"),
    });
    const l = await client.logs.create({ project: p.key, name: uniqueName("log") });
    await client.batch.send(client.logs.setGroupRequest(l.key, g.key));
    await renderFor(p.key);
    await waitFor(() => expandTreeRow(g.name));
    await findTreeRow(l.name);
    fireEvent.dragStart(getTreeRow(l.name), { dataTransfer: new DataTransfer() });
    fireEvent.dragOver(getList(), { dataTransfer: new DataTransfer() });
    expect(getList().hasAttribute("data-drag-over")).toBe(true);
    fireEvent.drop(getList(), { dataTransfer: new DataTransfer() });
    await waitFor(async () => {
      const [moved] = await client.logs.retrieve({ key: [l.key] });
      expect(moved.project).toBe(p.key);
      expect(moved.group).toBeUndefined();
    });
  });

  it("should keep a visualization in its group on a drop on a sibling in the group", async () => {
    const p = await createProject();
    const g = await client.groups.create({
      parent: project.resourceID(p.key),
      name: uniqueName("group"),
    });
    const dragged = await client.logs.create({
      project: p.key,
      name: uniqueName("log"),
    });
    const sibling = await client.logs.create({
      project: p.key,
      name: uniqueName("log"),
    });
    await client.batch.send(
      client.logs.setGroupRequest([dragged.key, sibling.key], g.key),
    );
    await renderFor(p.key);
    await waitFor(() => expandTreeRow(g.name));
    await findTreeRow(sibling.name);
    fireEvent.dragStart(getTreeRow(dragged.name), { dataTransfer: new DataTransfer() });
    fireEvent.dragOver(getTreeRow(sibling.name), { dataTransfer: new DataTransfer() });
    expect(getList().hasAttribute("data-drag-over")).toBe(false);
    const taken = !fireEvent.drop(getTreeRow(sibling.name), {
      dataTransfer: new DataTransfer(),
    });
    expect(taken).toBe(false);
    const [kept] = await client.logs.retrieve({ key: [dragged.key] });
    expect(kept.group).toBe(g.key);
  });

  it("should move a visualization out of its folder on a drop on a row at the top", async () => {
    const p = await createProject();
    const g = await client.groups.create({
      parent: project.resourceID(p.key),
      name: uniqueName("group"),
    });
    const dragged = await client.logs.create({
      project: p.key,
      name: uniqueName("log"),
    });
    const top = await client.logs.create({ project: p.key, name: uniqueName("log") });
    await client.batch.send(client.logs.setGroupRequest(dragged.key, g.key));
    await renderFor(p.key);
    await waitFor(() => expandTreeRow(g.name));
    await findTreeRow(dragged.name);
    fireEvent.dragStart(getTreeRow(dragged.name), { dataTransfer: new DataTransfer() });
    fireEvent.dragOver(getTreeRow(top.name), { dataTransfer: new DataTransfer() });
    expect(getList().hasAttribute("data-drag-over")).toBe(true);
    fireEvent.drop(getTreeRow(top.name), { dataTransfer: new DataTransfer() });
    await waitFor(async () => {
      const [moved] = await client.logs.retrieve({ key: [dragged.key] });
      expect(moved.project).toBe(p.key);
      expect(moved.group).toBeUndefined();
    });
  });

  it("should refuse a drop on empty space of a visualization already at the top", async () => {
    const p = await createProject();
    const l = await client.logs.create({ project: p.key, name: uniqueName("log") });
    await renderFor(p.key);
    fireEvent.dragStart(await findTreeRow(l.name), {
      dataTransfer: new DataTransfer(),
    });
    fireEvent.dragOver(getList(), { dataTransfer: new DataTransfer() });
    expect(getList().hasAttribute("data-drag-over")).toBe(false);
  });
});

describe("visualizations toolbar permissions", () => {
  it("should withhold the create actions from a viewer", async () => {
    const p = await createProject();
    await renderFor(p.key, await roles.get("Viewer"));
    expect(await screen.findByText("No visualizations")).toBeTruthy();
    expect(getIconButtons(document.body, "add")).toHaveLength(0);
    expect(screen.queryByText("Create visualization")).toBeNull();
  });
});
