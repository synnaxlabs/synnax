// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sift } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Sift } from "@/feature/sift";
import { createEnvironment, createRack } from "@/feature/sift/testutil";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  HOST_ID,
  openTreeRowContextMenu,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";

const client = createTestClient();

describe("Sift environment tree context menu", async () => {
  const rack = await createRack(client);

  it("should open the connect form from Edit connection", async () => {
    const environment = await createEnvironment(client, rack.key);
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
        ...Sift.Environment.TREE_ITEMS,
      },
    });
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
    const { ContextMenu } = Sift.Environment.TREE_ITEMS.sift_environment;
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
});
