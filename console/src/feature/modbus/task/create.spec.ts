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
import { describe, expect, it } from "vitest";

import { Modbus } from "@/feature/modbus";
import { createModbusServer } from "@/feature/modbus/testutil";
import { createWithHook } from "@/platform/task/testutil";

const client = createTestClient();

describe("Modbus.Task create", () => {
  it("should create a read task with one channel on the given server", async () => {
    const dev = await createModbusServer(client);
    const tsk = await createWithHook(
      Modbus.Task.useCreateRead,
      Modbus.Task.READ_SCHEMAS,
      { deviceKey: dev.key },
    );
    expect(tsk.config.device).toBe(dev.key);
    expect(tsk.config.channels).toHaveLength(1);
  });

  it("should create a write task with one channel on the given server", async () => {
    const dev = await createModbusServer(client);
    const tsk = await createWithHook(
      Modbus.Task.useCreateWrite,
      Modbus.Task.WRITE_SCHEMAS,
      { deviceKey: dev.key },
    );
    expect(tsk.config.device).toBe(dev.key);
    expect(tsk.config.channels).toHaveLength(1);
  });

  it("should take the only server on the rack", async () => {
    const rack = await client.racks.create({ name: uniqueName("modbus_rack") });
    const server = await createModbusServer(client, { rack: rack.key });
    const tsk = await createWithHook(
      Modbus.Task.useCreateRead,
      Modbus.Task.READ_SCHEMAS,
      { rackKey: rack.key },
    );
    expect(tsk.config.device).toBe(server.key);
  });

  it("should leave the server empty when the rack has several", async () => {
    const rack = await client.racks.create({ name: uniqueName("modbus_rack") });
    await createModbusServer(client, { rack: rack.key });
    await createModbusServer(client, { rack: rack.key });
    const tsk = await createWithHook(
      Modbus.Task.useCreateWrite,
      Modbus.Task.WRITE_SCHEMAS,
      { rackKey: rack.key },
    );
    expect(tsk.config.device).toBeUndefined();
  });
});
