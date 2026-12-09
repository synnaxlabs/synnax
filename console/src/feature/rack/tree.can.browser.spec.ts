// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, it, vi } from "vitest";

import { CAN } from "@/feature/can";
import { Rack } from "@/feature/rack";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  expandTreeRow,
  findTreeRow,
  HOST_ID,
  renderLiveTree,
} from "@/platform/tree/testutil";

vi.mock("@/flags", async (importOriginal) => {
  const { FLAGS } = await importOriginal<{ FLAGS: object }>();
  return { FLAGS: { ...FLAGS, typedCANBuses: true } };
});

const client = createTestClient();

describe("rack children with typed CAN buses", () => {
  it("should list the CAN buses of the rack", async () => {
    const r = await client.racks.create({ name: uniqueName("rack") });
    const bus = await client.can.buses.create({
      rack: r.key,
      name: uniqueName("can_bus"),
      backend: "socketcan",
      interface: "can0",
      bitrate: 500000,
      listenOnly: false,
    });
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...Rack.TREE_ITEMS,
        ...CAN.Bus.TREE_ITEMS,
        ...createHostItems((c) => [
          Tree.createSource(c.racks, { key: [r.key] }, (rk) =>
            Tree.toResource("rack")(rk.payload),
          ),
        ]),
      },
    });
    await findTreeRow(r.name);
    expandTreeRow(r.name);
    await findTreeRow(bus.name);
  });
});
