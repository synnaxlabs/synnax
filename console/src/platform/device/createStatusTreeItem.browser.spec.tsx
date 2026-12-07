// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { device } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Flux } from "@synnaxlabs/pluto";
import { verbs } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/platform/device";
import { createResource, renderTreeContextMenu } from "@/platform/tree/testutil";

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
});
