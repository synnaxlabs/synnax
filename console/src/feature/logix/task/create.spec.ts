// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { describe, expect, it } from "vitest";

import { Logix } from "@/feature/logix";
import { createController, createRack } from "@/feature/logix/testutil";
import { createWithHook } from "@/platform/task/testutil";

const client = createTestClient();

const { createReadChannel, createWriteChannel } = Logix.Task;

describe("Logix.Task create", () => {
  it("should create a read task with one channel on the given controller", async () => {
    const { key } = await createController(client);
    const { config } = await createWithHook(
      Logix.Task.useCreateRead,
      Logix.Task.READ_SCHEMAS,
      { deviceKey: key },
    );
    expect(config.device).toBe(key);
    expect(config.channels).toHaveLength(1);
  });

  it("should create a write task with one channel on the given controller", async () => {
    const { key } = await createController(client);
    const { config } = await createWithHook(
      Logix.Task.useCreateWrite,
      Logix.Task.WRITE_SCHEMAS,
      { deviceKey: key },
    );
    expect(config.device).toBe(key);
    expect(config.channels).toHaveLength(1);
  });

  it("should take the only controller on the rack", async () => {
    const controller = await createController(client);
    const { config } = await createWithHook(
      Logix.Task.useCreateRead,
      Logix.Task.READ_SCHEMAS,
      { rackKey: controller.rack },
    );
    expect(config.device).toBe(controller.key);
  });

  it("should leave the controller empty when the rack has several", async () => {
    const rack = await createRack(client);
    await createController(client, { rack: rack.key });
    await createController(client, { rack: rack.key });
    const { config } = await createWithHook(
      Logix.Task.useCreateWrite,
      Logix.Task.WRITE_SCHEMAS,
      { rackKey: rack.key },
    );
    expect(config.device).toBeUndefined();
  });

  it("should copy the data type of a channel, but not its tag or its channel", () => {
    const read = { ...createReadChannel([]), tag: "Rate", channel: 5 };
    const write = { ...createWriteChannel([]), tag: "Rate", cmdChannel: 5 };
    expect(createReadChannel([{ ...read, dataType: "int32" }])).toMatchObject({
      dataType: "int32",
      tag: "",
      channel: 0,
    });
    expect(createWriteChannel([{ ...write, dataType: "uint8" }])).toMatchObject({
      dataType: "uint8",
      tag: "",
      cmdChannel: 0,
    });
  });
});
