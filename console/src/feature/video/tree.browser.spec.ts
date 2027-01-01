// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, project, video } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Project } from "@/feature/project";
import { Video } from "@/feature/video";
import {
  createResource,
  findModalButton,
  findTreeRow,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";
import { resolveFocusedTab } from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const Item = Video.TREE_ITEMS.video;

const createVideo = async () => {
  const proj = await client.projects.create({
    name: uniqueName("project"),
  });
  return await client.videos.create({ project: proj.key, name: uniqueName("video") });
};

const videoResource = (key: string, name: string) =>
  createResource(video.resourceID(key), name);

describe("video tree item", () => {
  it("should offer Reload Console", async () => {
    const l = await createVideo();
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [videoResource(l.key, l.name)],
    });
    expect(await screen.findByText("Reload Console")).toBeTruthy();
  });

  it("should expose rename, group, delete, export, and link actions", async () => {
    const l = await createVideo();
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [videoResource(l.key, l.name)],
    });
    expect(await screen.findByText("Rename")).toBeTruthy();
    expect(screen.getByText("Delete")).toBeTruthy();
    expect(screen.getByText("Export")).toBeTruthy();
    expect(screen.getByText("Copy link")).toBeTruthy();
    expect(screen.getByText("Copy as JSON")).toBeTruthy();
  });

  it("should delete the video view from the Core after confirmation", async () => {
    const l = await createVideo();
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client,
      resources: [videoResource(l.key, l.name)],
    });
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText(`Are you sure you want to delete ${l.name}?`);
    fireEvent.click(findModalButton("Delete"));
    await waitFor(async () => {
      await expect(client.videos.retrieve(l.key)).rejects.toSatisfy((e) =>
        NotFoundError.matches(e),
      );
    });
  });

  it("should place a video view layout when the resource is double-clicked", async () => {
    const proj = await client.projects.create({
      name: uniqueName("project"),
    });
    const l = await client.videos.create({
      project: proj.key,
      name: uniqueName("video"),
    });
    const { store } = await renderLiveTree({
      client,
      root: project.resourceID(proj.key),
      items: { ...Project.TREE_ITEMS, ...Video.TREE_ITEMS },
    });
    fireEvent.doubleClick(await findTreeRow(l.name));
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.key).toBe(l.key);
  });

  it("should haul a mosaic tab creation item", () => {
    const res = videoResource("abc", "l");
    const items = Item.haulItems(res, client);
    expect(items).toHaveLength(1);
  });
});

describe("permission to write the video view", () => {
  it("should withhold rename and delete from a viewer, keeping the read actions", async () => {
    const l = await createVideo();
    assertDefined(Item.ContextMenu);
    await renderTreeContextMenu(Item.ContextMenu, {
      client: await roles.get("Viewer"),
      resources: [videoResource(l.key, l.name)],
    });
    expect(await screen.findByText("Copy as JSON")).toBeTruthy();
    expect(screen.getByText("Export")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
    expect(screen.queryByText("Delete")).toBeNull();
  });
});
