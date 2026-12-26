// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, log, project, query, resource, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Haul } from "@synnaxlabs/lyra/haul";
import { stubClipboardWrite } from "@synnaxlabs/lyra/testutil";
import { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { strings } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Group } from "@/feature/group";
import { Log } from "@/feature/log";
import { Project } from "@/feature/project";
import { Schematic } from "@/feature/schematic";
import { Link } from "@/platform/link";
import { Tree } from "@/platform/tree";
import {
  createResource,
  expandTreeRow,
  findTreeRow,
  getTreeRow,
  renderCopyContextMenuItem,
  renderLiveTree,
} from "@/platform/tree/testutil";
import { createCore, createCoreState } from "@/session/core/testutil";
import { dragOnto } from "@/testutil";

const client = createTestClient();

const Item = Project.TREE_ITEMS.project;

const createProject = async () =>
  await client.projects.create({ name: uniqueName("project") });

const projectResource = (key: string, name: string) =>
  createResource(project.resourceID(key), name);

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("project tree item", () => {
  // No tree shows a project row, but Copy in the project menu reads the item.
  it("should make Copy write a link to the project", async () => {
    const write = stubClipboardWrite();
    const core = createCore("Alpha", { clusterKey: "cluster-9" });
    await renderCopyContextMenuItem({
      resources: [projectResource("p1", "Stand")],
      items: Project.TREE_ITEMS,
      preloadedState: createCoreState([core], core.key),
    });
    fireEvent.click(screen.getByText("Copy"));
    await waitFor(() => expect(write).toHaveBeenCalledTimes(1));
    const [item] = write.mock.calls[0][0];
    const href = strings.escapeHTML(Link.create("cluster-9", project.resourceID("p1")));
    expect(await item.data["text/html"].text()).toBe(`<a href="${href}">Stand</a>`);
  });

  it("should only accept visualizations and groups on drop", () => {
    const source: Haul.Item = { key: "tree", type: PTree.HAUL_TYPE };
    const destination = projectResource("p1", "project");
    const root = project.TYPE_RESOURCE_ID;
    const canDrop = (key: string): boolean =>
      Item.canDrop({
        source,
        items: [PTree.createHaulItem(key)],
        root,
        destination,
        ancestors: [root],
        moved: [{ id: resource.parseID(key), name: key, ancestors: [root] }],
      });
    expect(canDrop("log:abc")).toBe(true);
    expect(canDrop("schematic:abc")).toBe(true);
    expect(canDrop("group:abc")).toBe(true);
    expect(canDrop("panel:abc")).toBe(false);
    expect(canDrop("channel:1")).toBe(false);
  });

  it("should refuse a drop of items already at the top of the project", () => {
    const destination = projectResource("p1", "project");
    expect(
      Item.canDrop({
        source: { key: "tree", type: PTree.HAUL_TYPE },
        items: [PTree.createHaulItem("log:abc")],
        root: destination.id,
        destination,
        ancestors: [],
        moved: [
          { id: resource.parseID("log:abc"), name: "log", ancestors: [destination.id] },
        ],
      }),
    ).toBe(false);
  });
});

describe("project tree children", () => {
  it("should list only the visualizations and their groups", async () => {
    const p = await createProject();
    const id = project.resourceID(p.key);
    const g = await client.groups.create({ parent: id, name: uniqueName("group") });
    const s = await client.schematics.create({
      project: p.key,
      name: uniqueName("schematic"),
    });
    const l = await client.logs.create({ project: p.key, name: uniqueName("log") });
    await client.batch.send(client.logs.setGroupRequest(l.key, g.key));
    // The folders of shared items and of channels hold no visualizations.
    await client.groups.create({
      parent: id,
      scope: "color",
      name: uniqueName("palette"),
    });
    await client.groups.create({
      parent: id,
      scope: "channel",
      name: uniqueName("pressure"),
    });
    // The panel strip lists panels, so the project tree leaves them out.
    await client.panels.create({
      project: p.key,
      name: uniqueName("panel"),
      root: { variant: "leaf", tabs: [] },
    });
    await client.lineplots.create({
      project: (await createProject()).key,
      name: "other",
    });
    assertDefined(Item.children);
    const sources = Item.children({ client, id, root: project.TYPE_RESOURCE_ID });
    const listed = await Promise.all(sources.map(async (src) => await src.retrieve()));
    expect(
      listed.flatMap(({ resources }) => resources.map(({ name }) => name)),
    ).toEqual([g.name, s.name]);
  });
});

describe("project tree drop", () => {
  it("should move visualizations and groups dropped from another project", async () => {
    const src = await createProject();
    const dst = await createProject();
    const srcID = project.resourceID(src.key);
    const ancestors = [srcID, project.TYPE_RESOURCE_ID];
    const s = await client.schematics.create({
      project: src.key,
      name: uniqueName("schematic"),
    });
    const g = await client.groups.create({ parent: srcID, name: uniqueName("group") });
    const l = await client.logs.create({ project: src.key, name: uniqueName("log") });
    await client.batch.send(client.logs.setGroupRequest(l.key, g.key));
    assertDefined(Item.drop);
    await Item.drop({
      client,
      destination: projectResource(dst.key, dst.name),
      ancestors: [],
      items: [
        { id: schematic.resourceID(s.key), name: s.name, ancestors },
        { id: group.resourceID(g.key), name: g.name, ancestors },
      ],
    });
    const [movedSchematic] = await client.schematics.retrieve({ projects: [dst.key] });
    expect(movedSchematic.key).toBe(s.key);
    const [movedLog] = await client.logs.retrieve({ projects: [dst.key] });
    expect(movedLog.key).toBe(l.key);
    expect(movedLog.group).toBe(g.key);
    const [movedGroup] = await client.groups.retrieve({
      parents: [project.resourceID(dst.key)],
    });
    expect(movedGroup?.key).toBe(g.key);
  });

  it("should leave visualizations dropped within their own project there", async () => {
    const p = await createProject();
    const id = project.resourceID(p.key);
    const g = await client.groups.create({ parent: id, name: uniqueName("group") });
    const l = await client.logs.create({ project: p.key, name: uniqueName("log") });
    await client.batch.send(client.logs.setGroupRequest(l.key, g.key));
    assertDefined(Item.drop);
    await Item.drop({
      client,
      destination: projectResource(p.key, p.name),
      ancestors: [],
      items: [
        {
          id: log.resourceID(l.key),
          name: l.name,
          ancestors: [group.resourceID(g.key), id, project.TYPE_RESOURCE_ID],
        },
      ],
    });
    const [moved] = await client.logs.retrieve({ projects: [p.key] });
    expect(moved.key).toBe(l.key);
    expect(moved.group).toBeUndefined();
  });
});

describe("project tree drop on a row", () => {
  const ITEMS: Tree.Items = {
    ...Project.TREE_ITEMS,
    ...Log.TREE_ITEMS,
    ...Schematic.TREE_ITEMS,
    ...Group.createTreeItems([Log.GROUP_MEMBER, Schematic.GROUP_MEMBER]),
  };

  // The shared Core holds every project the suite made, so the tree lists only these.
  const renderProjects = async (...keys: string[]) =>
    await renderLiveTree({
      client,
      root: project.TYPE_RESOURCE_ID,
      items: ITEMS,
      listRoot: (c) => [
        Tree.createSource(
          c.projects,
          query.keysRequest(keys),
          Tree.toResource("project"),
        ),
      ],
    });

  it("should move a visualization dropped on a visualization into its project", async () => {
    const src = await createProject();
    const dst = await createProject();
    const s = await client.schematics.create({
      project: src.key,
      name: uniqueName("schematic"),
    });
    const l = await client.logs.create({ project: dst.key, name: uniqueName("log") });
    await renderProjects(src.key, dst.key);
    await findTreeRow(src.name);
    expandTreeRow(src.name);
    expandTreeRow(dst.name);
    await findTreeRow(s.name);
    await findTreeRow(l.name);
    dragOnto(getTreeRow(s.name), getTreeRow(l.name));
    await waitFor(async () =>
      expect(
        (await client.schematics.retrieve({ projects: [dst.key] })).map(
          ({ key }) => key,
        ),
      ).toEqual([s.key]),
    );
  });

  it("should move a visualization dropped on a visualization into its group", async () => {
    const p = await createProject();
    const g = await client.groups.create({
      parent: project.resourceID(p.key),
      name: uniqueName("group"),
    });
    const l = await client.logs.create({ project: p.key, name: uniqueName("log") });
    await client.batch.send(client.logs.setGroupRequest(l.key, g.key));
    const s = await client.schematics.create({
      project: p.key,
      name: uniqueName("schematic"),
    });
    await renderProjects(p.key);
    await findTreeRow(p.name);
    expandTreeRow(p.name);
    await findTreeRow(g.name);
    expandTreeRow(g.name);
    await findTreeRow(l.name);
    dragOnto(getTreeRow(s.name), getTreeRow(l.name));
    await waitFor(async () =>
      expect((await client.schematics.retrieve({ key: s.key })).group).toBe(g.key),
    );
  });
});
