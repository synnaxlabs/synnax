// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sift, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Sift } from "@/feature/sift";
import { createEnvironment, createRack } from "@/feature/sift/testutil";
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
import { resolveFocusedTab } from "@/testutil";

const client = createTestClient();

const renderEnvironment = async (environment: sift.environment.Environment) =>
  await renderLiveTree({
    client,
    root: HOST_ID,
    items: {
      ...createHostItems((c) => [
        Tree.createSource(
          c.sift.environments,
          { where: { key: { eq: environment.key } } },
          Tree.toResource("sift_environment"),
        ),
      ]),
      ...Sift.TREE_ITEMS,
    },
  });

describe("Sift environment tree context menu", async () => {
  const rack = await createRack(client);

  it("should open the connect form from Edit connection", async () => {
    const environment = await createEnvironment(client, rack.key);
    await renderEnvironment(environment);
    await openTreeRowContextMenu(environment.name);
    const edit = await screen.findByText("Edit connection");
    await act(async () => {
      fireEvent.click(edit);
    });
    expect(await screen.findByDisplayValue("api.siftstack.com")).toBeTruthy();
  });

  it("should not offer Edit connection for several environments", async () => {
    const environments = [
      await createEnvironment(client, rack.key),
      await createEnvironment(client, rack.key),
    ];
    const { ContextMenu } = Sift.TREE_ITEMS.sift_environment;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: environments.map((r) =>
        createResource(sift.environment.resourceID(r.key), r.name),
      ),
    });
    await screen.findByText("Delete");
    expect(screen.queryByText("Edit connection")).toBeNull();
  });

  it("should create a stream task draft bound to one environment", async () => {
    const environment = await createEnvironment(client, rack.key);
    const { ContextMenu } = Sift.TREE_ITEMS.sift_environment;
    assertDefined(ContextMenu);
    const { store } = await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [
        createResource(sift.environment.resourceID(environment.key), environment.name),
      ],
    });
    const proj = await client.projects.create({ name: uniqueName("proj") });
    store.dispatch(Session.Project.select(proj.key));
    fireEvent.click(await screen.findByText("Create stream task"));
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe(task.TYPE_RESOURCE_ID.type);
    const created = await client.tasks.retrieve({ key: tab.resource.key });
    expect(created.type).toBe(Sift.Task.STREAM_TYPE);
    expect(created.config).toMatchObject({ device: environment.key });
  });

  it("should not offer task creation for several environments", async () => {
    const environments = [
      await createEnvironment(client, rack.key),
      await createEnvironment(client, rack.key),
    ];
    const { ContextMenu } = Sift.TREE_ITEMS.sift_environment;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: environments.map((r) =>
        createResource(sift.environment.resourceID(r.key), r.name),
      ),
    });
    await screen.findByText("Delete");
    expect(screen.queryByText("Create stream task")).toBeNull();
  });
});

describe("Sift environment tree row", async () => {
  const rack = await createRack(client);

  it("should bracket an IPv6 host before the port", async () => {
    const environment = await createEnvironment(client, rack.key, {
      address: { host: "fe80::1", port: 443 },
    });
    await renderEnvironment(environment);
    const row = await findTreeRow(environment.name);
    await waitFor(() => expect(row.textContent).toContain("[fe80::1]:443"));
  });
});
