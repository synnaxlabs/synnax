// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, ni, rack as rackClient } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { assertDefined, expectAlways } from "@synnaxlabs/x/testutil";
import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/feature/device";
import { Rack } from "@/feature/rack";
import {
  findTreeRow,
  itemName,
  renderToolbar,
  searchTree,
} from "@/platform/tree/testutil";
import {
  createTestClientWithGrants,
  findIconButton,
  type Grants,
  queryIconButton,
  renderHookWithConsole,
  uniqueToken,
} from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

describe("device/Toolbar", () => {
  it("lists a created rack in the devices tree", async () => {
    const rack = await client.racks.create({ name: `${uniqueToken()}_rack` });
    // The tree lists only the racks that its subject can read. Other specs leave their
    // racks in the Core.
    const reader = await createTestClientWithGrants(client, {
      retrieve: [rackClient.resourceID(rack.key)],
    });
    await renderToolbar(Device.TOOLBAR.content, {
      client: reader,
      items: Rack.TREE_ITEMS,
    });
    await screen.findByText("Devices");
    expect(await findTreeRow(rack.name)).toBeTruthy();
  });
});

describe("device/Toolbar search", () => {
  it("should find a rack by name", async () => {
    const tok = uniqueToken();
    const rack = await client.racks.create({ name: `${tok}_stand` });
    await renderToolbar(Device.TOOLBAR.content, { client, items: Rack.TREE_ITEMS });
    await screen.findByText("Devices");
    searchTree(tok);
    expect(await findTreeRow(itemName(rack.name))).toBeTruthy();
  });
});

describe("device toolbar permissions", () => {
  it("should hide the toolbar from a subject who cannot read devices", async () => {
    const denied = await createTestClientWithGrants(client);
    assertDefined(Device.TOOLBAR.useVisible);
    const { result } = await renderHookWithConsole(Device.TOOLBAR.useVisible, {
      client: denied,
    });
    await waitFor(() => expect(result.current).toBe(false));
  });

  it("should offer the toolbar to a subject who may read one kind of device", async () => {
    assertDefined(Device.TOOLBAR.useVisible);
    const { result } = await renderHookWithConsole(Device.TOOLBAR.useVisible, {
      client: await createTestClientWithGrants(client, {
        retrieve: [ni.device.TYPE_RESOURCE_ID],
      }),
    });
    await waitFor(() => expect(result.current).toBe(true));
  });

  const READS = [
    ni.device.TYPE_RESOURCE_ID,
    rackClient.TYPE_RESOURCE_ID,
    group.TYPE_RESOURCE_ID,
  ];

  const renderRackActions = async (grants: Grants) =>
    await renderToolbar(Device.TOOLBAR.content, {
      client: await createTestClientWithGrants(client, grants),
      items: Rack.TREE_ITEMS,
    });

  it("should withhold Create rack from a subject who cannot create racks", async () => {
    await renderRackActions({
      retrieve: READS,
      update: [rackClient.TYPE_RESOURCE_ID],
    });
    await screen.findByText("Devices");
    await expectAlways(() =>
      expect(queryIconButton(document.body, "rack-create")).toBeNull(),
    );
  });

  it("should offer Create rack to a subject who may create racks", async () => {
    await renderRackActions({
      retrieve: READS,
      create: [rackClient.TYPE_RESOURCE_ID],
    });
    expect(await findIconButton(document.body, "rack-create")).toBeTruthy();
  });

  it("should offer the toolbar to a viewer, who may read devices", async () => {
    assertDefined(Device.TOOLBAR.useVisible);
    const { result } = await renderHookWithConsole(Device.TOOLBAR.useVisible, {
      client: await roles.get("Viewer"),
    });
    await waitFor(() => expect(result.current).toBe(true));
  });
});
