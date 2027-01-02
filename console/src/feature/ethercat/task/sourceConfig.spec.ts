// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import { createMaster, createRepeatedNamePDOs } from "@/feature/ethercat/testutil";

const client = createTestClient();

const { addresses } = EtherCAT.Task.SOURCE_CONFIG;

describe("SOURCE_CONFIG", () => {
  it("should list the entries of a slave by name, the free ones apart", async () => {
    const { key: rack } = await client.racks.create({ name: uniqueName("rack") });
    const master = await createMaster(client, rack);
    const { key } = await client.ethercat.slaves.create({
      rack,
      master: master.key,
      name: uniqueName("slave"),
      serial: 1,
      vendorID: 2,
      productCode: 3,
      revision: 1,
      pdos: createRepeatedNamePDOs(),
    });
    const { key: channel } = await client.channels.create({
      name: uniqueName("ch").replaceAll("-", "_"),
      dataType: DataType.UINT8,
      virtual: true,
    });
    await client.tasks.create({
      name: uniqueName("read"),
      type: "ethercat_read",
      rack,
      config: {
        channels: [
          {
            key: "a",
            type: "entry",
            device: key,
            index: 0x6010,
            subIndex: 1,
            dataType: "uint8",
            channel,
          },
        ],
      },
    });
    const listed = await addresses?.retrieve(client, key, []);
    expect(listed).toHaveLength(16);
    expect(listed?.slice(0, 2)).toEqual([
      {
        address: "0x6000:01",
        terminal: "0x6000:01",
        label: "Channel 1 › Input",
        kind: "inputs",
        free: true,
      },
      {
        address: "0x6010:01",
        terminal: "0x6010:01",
        label: "Channel 2 › Input",
        kind: "inputs",
        free: false,
      },
    ]);
    expect(listed?.[8]).toMatchObject({ address: "0x7000:01", kind: "outputs" });
  });

  it.each([
    ["ethercat_read", "inputs"],
    ["ethercat_write", "outputs"],
  ])("should give an entry in a %s the kind %s", (taskType, kind) => {
    expect(addresses?.kindOf({ address: "0x6000:01", taskType })).toBe(kind);
  });
});
