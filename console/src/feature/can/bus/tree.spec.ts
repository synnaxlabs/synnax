// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { createBus, createBusRack } from "@/feature/can/testutil";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  findTreeRow,
  HOST_ID,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";

const client = createTestClient();

describe("CAN bus tree item", async () => {
  const rack = await createBusRack(client);
  const renderPortTree = async (): Promise<can.bus.Bus> => {
    const bus = await createBus(client, rack.key);
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.can.buses,
            { where: { rack: { eq: rack.key } } },
            Tree.toResource("can_bus"),
          ),
        ]),
        ...CAN.Bus.TREE_ITEMS,
      },
    });
    return bus;
  };

  it("should list the bus on the rack", async () => {
    const { name } = await renderPortTree();
    expect(await findTreeRow(name)).not.toBeNull();
  });

  it("should show a rename from another client", async () => {
    const bus = await renderPortTree();
    await findTreeRow(bus.name);
    const renamed = uniqueName("renamed");
    await createTestClient().can.buses.dispatch(
      bus.key,
      can.bus.set({ path: ["name"], value: renamed }),
    );
    await waitFor(async () => expect(await findTreeRow(renamed)).not.toBeNull());
  });

  it("should preview a dragged bus with its type name", () => {
    render(
      CAN.Bus.TREE_ITEMS.can_bus.haulPreview({
        resource: createResource(can.bus.resourceID(uuid.create()), "Bus A"),
        client,
        count: 1,
        resolveColor: () => undefined,
      }),
    );
    expect(screen.getByText("Bus A")).toBeTruthy();
    expect(screen.getByText("CAN bus")).toBeTruthy();
  });
});

describe("CAN bus tree context menu", () => {
  it("should copy the bus as JSON", async () => {
    const writeText = stubClipboardWriteText();
    const rack = await createBusRack(client);
    const record = await createBus(client, rack.key);
    const { ContextMenu } = CAN.Bus.TREE_ITEMS.can_bus;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(can.bus.resourceID(record.key), record.name)],
    });
    fireEvent.click(await screen.findByText("Copy as JSON"));
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(JSON.parse(String(writeText.mock.calls[0][0]))).toMatchObject({
      key: record.key,
      name: record.name,
    });
  });
});
