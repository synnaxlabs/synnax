// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { device, query, rack, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Device as PDevice, Flux } from "@synnaxlabs/pluto";
import { verbs } from "@synnaxlabs/x";
import { assertDefined, expectAlways } from "@synnaxlabs/x/testutil";
import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/platform/device";
import { createTestDevice } from "@/platform/device/testutil";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  findTreeRow,
  HOST_ID,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";
import { createTestClientWithGrants } from "@/testutil";

const client = createTestClient();

const { useUpdate: useDelete } = Flux.createUpdate<string | string[]>({
  name: "Spec device",
  verbs: verbs.DELETE,
  update: async ({ data }) => data,
});

const SpecTaskItem: Device.TaskContextMenuItem = Object.assign(
  ({ deviceKeys }: Device.TaskContextMenuItemProps) => (
    <span>Create spec task on {deviceKeys.join(", ")}</span>
  ),
  { itemKey: "spec.task", multiDevice: false },
);

const { ContextMenu } = Device.createStatusTreeItem({
  typeName: "Spec device",
  icon: <Icon.Device />,
  resourceID: device.resourceID,
  useRetrieve: () => ({}),
  useDelete,
  taskItems: [SpecTaskItem],
  location: { value: () => "" },
});

describe("Device.createStatusTreeItem", () => {
  it("should offer the task items for one resource", async () => {
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(device.resourceID("one"), "One")],
    });
    expect(await screen.findByText("Create spec task on one")).toBeTruthy();
  });

  it("should not offer the task items for several resources", async () => {
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [
        createResource(device.resourceID("one"), "One"),
        createResource(device.resourceID("two"), "Two"),
      ],
    });
    await screen.findByText("Delete");
    expect(screen.queryByText(/Create spec task/)).toBeNull();
  });

  it("should offer the task items to a user who can create tasks", async () => {
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client: await createTestClientWithGrants(client, {
        retrieve: [device.TYPE_RESOURCE_ID],
        create: [task.TYPE_RESOURCE_ID],
      }),
      resources: [createResource(device.resourceID("one"), "One")],
    });
    expect(await screen.findByText("Create spec task on one")).toBeTruthy();
  });

  it("should not offer the task items to a user who cannot create tasks", async () => {
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client: await createTestClientWithGrants(client, {
        retrieve: [device.TYPE_RESOURCE_ID],
        delete: [device.TYPE_RESOURCE_ID],
      }),
      resources: [createResource(device.resourceID("one"), "One")],
    });
    await screen.findByText("Delete");
    await expectAlways(() => expect(screen.queryByText(/Create spec task/)).toBeNull());
  });

  it("should show the location of the record in the format given", async () => {
    const dev = await createTestDevice(client, { location: "opc.tcp://10.0.0.5:4840" });
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.devices,
            query.keysRequest([dev.key]),
            Tree.toResource("device"),
          ),
        ]),
        device: Device.createStatusTreeItem({
          typeName: "Device",
          icon: <Icon.Logo.OPCUA />,
          resourceID: device.resourceID,
          useRetrieve: PDevice.useResult,
          useDelete: PDevice.useDelete,
          location: {
            value: ({ location }) => location,
            format: { shape: "address", hiddenSchemes: ["opc.tcp://"] },
          },
        }),
      },
    });
    const row = await findTreeRow(dev.name);
    await waitFor(() => expect(row.textContent).toContain("10.0.0.5:4840"));
    expect(row.textContent).not.toContain("opc.tcp://");
  });

  it("should offer to group a resource under a rack", async () => {
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(device.resourceID("one"), "One")],
      rootID: device.TYPE_RESOURCE_ID,
      parentID: rack.resourceID(1),
    });
    expect(await screen.findByText("Group selection")).toBeTruthy();
  });
});
