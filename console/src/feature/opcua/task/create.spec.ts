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

import { OPCUA } from "@/feature/opcua";
import { createOPCServer } from "@/feature/opcua/testutil";
import { createWithHook } from "@/platform/task/testutil";

const client = createTestClient();

describe("OPCUA.Task create", () => {
  it("should create a read task on the given server", async () => {
    const server = await createOPCServer(client);
    const tsk = await createWithHook(
      OPCUA.Task.useCreateRead,
      OPCUA.Task.READ_SCHEMAS,
      {
        deviceKey: server.key,
      },
    );
    expect(tsk.name).toMatch(/^OPC UA read task( \(\d+\))?$/);
    expect(tsk.config.device).toBe(server.key);
  });

  it("should create a read task with the given config", async () => {
    const config = OPCUA.Task.READ_SCHEMAS.config.parse({ sampleRate: 7 });
    const tsk = await createWithHook(
      OPCUA.Task.useCreateRead,
      OPCUA.Task.READ_SCHEMAS,
      {
        config,
      },
    );
    expect(tsk.config.sampleRate).toBe(7);
  });

  it("should create a write task on the given server", async () => {
    const server = await createOPCServer(client);
    const tsk = await createWithHook(
      OPCUA.Task.useCreateWrite,
      OPCUA.Task.WRITE_SCHEMAS,
      { deviceKey: server.key },
    );
    expect(tsk.name).toMatch(/^OPC UA write task( \(\d+\))?$/);
    expect(tsk.config.device).toBe(server.key);
  });

  it("should create a write task with the given config", async () => {
    const config = OPCUA.Task.WRITE_SCHEMAS.config.parse({ autoStart: true });
    const tsk = await createWithHook(
      OPCUA.Task.useCreateWrite,
      OPCUA.Task.WRITE_SCHEMAS,
      { config },
    );
    expect(tsk.config.autoStart).toBe(true);
  });

  it("should take the only server on the rack", async () => {
    const rack = await client.racks.create({ name: uniqueName("opcua_rack") });
    const server = await createOPCServer(client, { rack: rack.key });
    const tsk = await createWithHook(
      OPCUA.Task.useCreateRead,
      OPCUA.Task.READ_SCHEMAS,
      { rackKey: rack.key },
    );
    expect(tsk.config.device).toBe(server.key);
  });

  it("should leave the server empty when the rack has several", async () => {
    const rack = await client.racks.create({ name: uniqueName("opcua_rack") });
    await createOPCServer(client, { rack: rack.key });
    await createOPCServer(client, { rack: rack.key });
    const tsk = await createWithHook(
      OPCUA.Task.useCreateWrite,
      OPCUA.Task.WRITE_SCHEMAS,
      { rackKey: rack.key },
    );
    expect(tsk.config.device).toBeUndefined();
  });
});
