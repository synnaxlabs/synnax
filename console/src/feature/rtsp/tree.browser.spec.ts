// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rtsp } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { RTSP } from "@/feature/rtsp";
import { createCamera, createRack } from "@/feature/rtsp/testutil";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  findTreeRow,
  HOST_ID,
  openTreeRowContextMenu,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";
import { Session } from "@/session";
import { createTestStore, resolveFocusedTab } from "@/testutil";

const client = createTestClient();

const renderTree = async (key: rtsp.camera.Key) =>
  await renderLiveTree({
    client,
    root: HOST_ID,
    items: {
      ...createHostItems((c) => [
        Tree.createSource(
          c.rtsp.cameras,
          { where: { key: { eq: key } } },
          Tree.toResource("rtsp_camera"),
        ),
      ]),
      ...RTSP.TREE_ITEMS,
    },
  });

describe("RTSP camera tree item", async () => {
  const rack = await createRack(client);

  it("should show the address of the camera without the scheme", async () => {
    const camera = await createCamera(client, rack.key);
    await renderTree(camera.key);
    const row = await findTreeRow(camera.name);
    await waitFor(() => expect(row.textContent).toContain("127.0.0.1:8554"));
    expect(row.textContent).not.toContain("rtsp://");
  });

  it("should open the connect form from Edit connection", async () => {
    const camera = await createCamera(client, rack.key);
    await renderTree(camera.key);
    await openTreeRowContextMenu(camera.name);
    const edit = await screen.findByText("Edit connection");
    await act(async () => fireEvent.click(edit));
    expect(await screen.findByDisplayValue("127.0.0.1")).toBeTruthy();
  });

  it("should create a read task draft on the camera from its menu", async () => {
    const camera = await createCamera(client, rack.key);
    const { ContextMenu } = RTSP.TREE_ITEMS.rtsp_camera;
    assertDefined(ContextMenu);
    const store = await createTestStore();
    await renderTreeContextMenu(ContextMenu, {
      client,
      store,
      resources: [createResource(rtsp.camera.resourceID(camera.key), camera.name)],
    });
    const proj = await client.projects.create({ name: uniqueName("proj") });
    store.dispatch(Session.Project.select(proj.key));
    fireEvent.click(await screen.findByText("Create read task"));
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    const created = await client.tasks.retrieve({ key: tab.resource.key });
    expect(created.type).toBe(RTSP.Task.READ_TYPE);
    expect(created.config).toMatchObject({ device: camera.key });
  });
});
