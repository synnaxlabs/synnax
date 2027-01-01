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
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import {
  createBusSlave,
  createMaster,
  STATUS_ENTRY,
} from "@/feature/ethercat/testutil";
import { findLastButton, findLastEnabledButton } from "@/platform/modals/testutil";
import { createResource, renderTreeContextMenu } from "@/platform/tree/testutil";

const client = createTestClient();

describe("EtherCAT master context menu", async () => {
  const rack = await client.racks.create({ name: uniqueName("ethercat_rack") });

  const openDelete = async ({ key, name }: ethercat.master.Master): Promise<void> => {
    const { ContextMenu } = EtherCAT.Master.TREE_ITEMS.ethercat_master;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(ethercat.master.resourceID(key), name)],
    });
    fireEvent.click(await screen.findByText("Delete"));
  };

  it("should name the tasks that use a slave in place of a delete", async () => {
    const master = await createMaster(client, rack.key);
    const slave = await createBusSlave(client, master, {
      pdos: { inputs: [STATUS_ENTRY], outputs: [] },
    });
    const tsk = await rack.createTask({
      name: uniqueName("read"),
      type: EtherCAT.Task.READ_TYPE,
      config: EtherCAT.Task.READ_SCHEMAS.config.parse({
        channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY)],
      }),
    });
    await openDelete(master);
    await screen.findByText(`${master.name} is in use`);
    await screen.findByText(tsk.name);
    expect(findLastButton("Delete").getAttribute("aria-disabled")).toBe("true");
  });

  it("should delete a master with slaves that no task uses", async () => {
    const master = await createMaster(client, rack.key);
    const slave = await createBusSlave(client, master);
    await openDelete(master);
    await screen.findByText(`Are you sure you want to delete ${master.name}?`);
    await screen.findByText("Deleting a master also deletes the slaves on its bus.");
    fireEvent.click(await findLastEnabledButton("Delete"));
    await waitFor(async () =>
      expect(
        await client.ethercat.slaves.retrieve({ where: { key: { eq: slave.key } } }),
      ).toEqual([]),
    );
  });
});
