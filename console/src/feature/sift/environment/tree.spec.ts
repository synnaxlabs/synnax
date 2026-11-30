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
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Sift } from "@/feature/sift";
import { createEnvironment, createRack } from "@/feature/sift/testutil";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  findTreeRow,
  HOST_ID,
  renderLiveTree,
} from "@/platform/tree/testutil";

const client = createTestClient();

describe("Sift environment tree item", async () => {
  const rack = await createRack(client);
  const renderEnvironmentTree = async (): Promise<sift.environment.Environment> => {
    const env = await createEnvironment(client, rack.key);
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.sift.environments,
            { where: { rack: { eq: rack.key } } },
            Tree.toResource("sift_environment"),
          ),
        ]),
        ...Sift.Environment.TREE_ITEMS,
      },
    });
    return env;
  };

  it("should list the environment on the rack", async () => {
    const env = await renderEnvironmentTree();
    expect(await findTreeRow(env.name)).not.toBeNull();
  });

  it("should show the host of the environment", async () => {
    const env = await renderEnvironmentTree();
    const row = await findTreeRow(env.name);
    await waitFor(() => expect(row.textContent).toContain(env.address.host));
  });

  it("should show a rename from another client", async () => {
    const env = await renderEnvironmentTree();
    await findTreeRow(env.name);
    const renamed = uniqueName("renamed");
    await createTestClient().sift.environments.dispatch(
      env.key,
      sift.environment.set({ path: ["name"], value: renamed }),
    );
    await waitFor(async () => expect(await findTreeRow(renamed)).not.toBeNull());
  });

  it("should preview a dragged environment with its type name", () => {
    render(
      Sift.Environment.TREE_ITEMS.sift_environment.haulPreview({
        resource: createResource(sift.environment.resourceID(uuid.create()), "Env A"),
        client,
        count: 1,
        resolveColor: () => undefined,
      }),
    );
    expect(screen.getByText("Env A")).toBeTruthy();
    expect(screen.getByText("Sift environment")).toBeTruthy();
  });
});
