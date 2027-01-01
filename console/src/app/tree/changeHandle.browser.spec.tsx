// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, channel, rack, type resource, type Synnax } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Tree as App } from "@/app/tree";
import { createMaster, createSlave } from "@/feature/ethercat/testutil";
import { createTypedNIDevice } from "@/feature/ni/task/testutil";
import { Tree } from "@/platform/tree";
import { findTreeRow } from "@/platform/tree/testutil";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const openMenuOf = async (
  as: Synnax,
  record: Tree.Resource,
  root: resource.ID,
): Promise<void> => {
  const source: Tree.Source = {
    retrieve: async () => ({ resources: [record], more: false }),
    more: async () => {},
    retrieveAll: async () => [record],
    getCached: () => ({ resources: [record], more: false }),
    onChange: () => () => {},
  };
  const { wrapper } = await createConsoleWrapper({ client: as });
  render(
    <App.Context>
      <div style={{ width: 300, height: 600 }}>
        <Tree.Tree root={root} listRoot={() => [source]} />
      </div>
    </App.Context>,
    { wrapper },
  );
  const line = await findTreeRow(record.name);
  // The menu suspends as it loads what the user may do.
  await act(async () => {
    fireEvent.contextMenu(line);
  });
};

const createRack = async (): Promise<rack.Rack> =>
  await client.racks.create({ name: uniqueName("rack") });

describe("Change handle in the tree menus", () => {
  const RECORDS: [string, resource.ID, () => Promise<Tree.Resource>][] = [
    [
      "a folder",
      channel.TYPE_RESOURCE_ID,
      async () => {
        const { key, name } = await client.groups.create({
          scope: "channel",
          name: uniqueName("folder"),
        });
        return Tree.toResource("group")({ key, name });
      },
    ],
    [
      "an Arc folder",
      arc.TYPE_RESOURCE_ID,
      async () => {
        const { key: parent } = await client.arcs.folders.retrieveRoot();
        return Tree.toResource("arc_folder")(
          await client.arcs.folders.create({ parent, name: uniqueName("folder") }),
        );
      },
    ],
    [
      "a LabJack",
      rack.TYPE_RESOURCE_ID,
      async () => {
        const { key } = await createRack();
        return Tree.toResource("labjack_device")(
          await client.labjack.devices.create({
            rack: key,
            name: uniqueName("labjack"),
            serial: Math.floor(Math.random() * 0xfffffffe) + 1,
            connection: "LJM_ctUSB",
            model: "t7",
          }),
        );
      },
    ],
    [
      "an NI device",
      rack.TYPE_RESOURCE_ID,
      async () =>
        Tree.toResource("ni_device")(
          await createTypedNIDevice(client, (await createRack()).key),
        ),
    ],
    [
      "an EtherCAT master",
      rack.TYPE_RESOURCE_ID,
      async () =>
        Tree.toResource("ethercat_master")(
          await createMaster(client, (await createRack()).key),
        ),
    ],
    [
      "an EtherCAT slave",
      rack.TYPE_RESOURCE_ID,
      async () =>
        Tree.toResource("ethercat_slave")(
          await createSlave(
            client,
            await createMaster(client, (await createRack()).key),
          ),
        ),
    ],
  ];

  it.each(RECORDS)("should offer the item on %s", async (_, root, create) => {
    await openMenuOf(client, await create(), root);
    expect(await screen.findByText("Rename")).toBeTruthy();
    expect(screen.getByText("Change handle")).toBeTruthy();
  });

  it.each(RECORDS)(
    "should withhold the item on %s from a viewer",
    async (_, root, create) => {
      await openMenuOf(await roles.get("Viewer"), await create(), root);
      expect(await screen.findByText("Reload Console")).toBeTruthy();
      expect(screen.queryByText("Rename")).toBeNull();
      expect(screen.queryByText("Change handle")).toBeNull();
    },
  );
});
