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
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import { createMaster, createSlave } from "@/feature/ethercat/testutil";
import { Device } from "@/platform/device";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  expandTreeRow,
  findTreeRow,
  HOST_ID,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";

const client = createTestClient();

describe("EtherCAT master tree item", async () => {
  const rack = await client.racks.create({ name: uniqueName("ethercat_rack") });
  const renderMasterTree = async (master: ethercat.master.Master): Promise<void> => {
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.ethercat.masters,
            { where: { rack: { eq: master.rack } } },
            Tree.toResource("ethercat_master"),
          ),
        ]),
        ...EtherCAT.Master.TREE_ITEMS,
        ...EtherCAT.Slave.TREE_ITEMS,
      },
    });
    await findTreeRow(master.name);
  };

  it("should list the slaves on the bus of the master", async () => {
    const master = await createMaster(client, rack.key);
    const slave = await createSlave(client, master);
    await renderMasterTree(master);
    act(() => expandTreeRow(master.name));
    expect(await findTreeRow(slave.name)).not.toBeNull();
  });

  it("should list the master and show a rename from another client", async () => {
    const master = await createMaster(client, rack.key);
    await renderMasterTree(master);
    const renamed = uniqueName("renamed");
    await createTestClient().ethercat.masters.dispatch(
      master.key,
      ethercat.master.set({ path: ["name"], value: renamed }),
    );
    await waitFor(async () => expect(await findTreeRow(renamed)).not.toBeNull());
  });

  it("should preview a dragged master with its type name", () => {
    render(
      EtherCAT.Master.TREE_ITEMS.ethercat_master.haulPreview({
        resource: createResource(ethercat.master.resourceID(uuid.create()), "Bus A"),
        client,
        count: 1,
        resolveColor: () => undefined,
      }),
    );
    expect(screen.getByText("Bus A")).toBeTruthy();
    expect(screen.getByText("EtherCAT master")).toBeTruthy();
  });

  it("should show a slave rename from another client", async () => {
    const master = await createMaster(client, rack.key);
    const slave = await createSlave(client, master);
    await renderMasterTree(master);
    act(() => expandTreeRow(master.name));
    await findTreeRow(slave.name);
    const renamed = uniqueName("renamed");
    await createTestClient().ethercat.slaves.dispatch(
      slave.key,
      ethercat.slave.set({ path: ["name"], value: renamed }),
    );
    await waitFor(async () => expect(await findTreeRow(renamed)).not.toBeNull());
  });

  it("should offer to group a master", async () => {
    const master = await createMaster(client, rack.key);
    const { ContextMenu } = EtherCAT.Master.TREE_ITEMS.ethercat_master;
    if (ContextMenu == null) throw new Error("no master menu");
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(ethercat.master.resourceID(master.key), master.name)],
      rootID: Device.SCOPE_RESOURCE_ID,
      parentID: { type: "rack", key: String(rack.key) },
    });
    expect(await screen.findByText("Move to new folder")).toBeTruthy();
  });

  it("should list a master in its group", async () => {
    const g = await client.groups.create({
      parent: { type: "rack", key: String(rack.key) },
      name: uniqueName("group"),
    });
    const master = await createMaster(client, rack.key);
    await client.ethercat.masters.dispatch(
      master.key,
      ethercat.master.set({ path: ["group"], value: g.key }),
    );
    const children = EtherCAT.Master.GROUP_MEMBER.children(client, g.key);
    const { resources } = await children.retrieve();
    expect(resources.map(({ name }) => name)).toEqual([master.name]);
  });
});
