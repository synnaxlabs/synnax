// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import { createBusSlave, createMaster } from "@/feature/ethercat/testutil";
import { createResource, renderTreeContextMenu } from "@/platform/tree/testutil";

const client = createTestClient();

describe("EtherCAT slave context menu", () => {
  it("should offer to replace a slave, and say that the bus stops", async () => {
    const rack = await client.racks.create({ name: uniqueName("ethercat_rack") });
    const slave = await createBusSlave(client, await createMaster(client, rack.key));
    const { ContextMenu } = EtherCAT.Slave.TREE_ITEMS.ethercat_slave;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(ethercat.slave.resourceID(slave.key), slave.name)],
    });
    fireEvent.click(await screen.findByText("Replace device"));
    await screen.findByText(`Replace ${slave.name}`);
    expect(
      screen.getByText(/Synnax first stops the EtherCAT tasks on the bus\./),
    ).toBeTruthy();
  });
});
