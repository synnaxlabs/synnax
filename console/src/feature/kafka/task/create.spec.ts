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

import { Kafka } from "@/feature/kafka";
import { createRack, createTypedCluster } from "@/feature/kafka/testutil";
import { createWithHook } from "@/platform/task/testutil";

const client = createTestClient();

describe("Kafka.Task create", () => {
  it("should create a read task on the given cluster", async () => {
    const dev = await createTypedCluster(client, (await createRack(client)).key);
    const tsk = await createWithHook(
      Kafka.Task.useCreateRead,
      Kafka.Task.READ_SCHEMAS,
      {
        deviceKey: dev.key,
      },
    );
    expect(tsk.name).toMatch(/^Kafka read task( \(\d+\))?$/);
    expect(tsk.config.device).toBe(dev.key);
  });

  it("should create a read task with the given config", async () => {
    const config = Kafka.Task.READ_SCHEMAS.config.parse({
      topics: [{ name: "pressure" }],
    });
    const tsk = await createWithHook(
      Kafka.Task.useCreateRead,
      Kafka.Task.READ_SCHEMAS,
      {
        config,
      },
    );
    expect(tsk.config.topics.map(({ name }) => name)).toEqual(["pressure"]);
  });

  it("should create a write task on the given cluster", async () => {
    const dev = await createTypedCluster(client, (await createRack(client)).key);
    const tsk = await createWithHook(
      Kafka.Task.useCreateWrite,
      Kafka.Task.WRITE_SCHEMAS,
      { deviceKey: dev.key },
    );
    expect(tsk.name).toMatch(/^Kafka write task( \(\d+\))?$/);
    expect(tsk.config.device).toBe(dev.key);
  });

  it("should create a write task with the given config", async () => {
    const config = Kafka.Task.WRITE_SCHEMAS.config.parse({ autoStart: true });
    const tsk = await createWithHook(
      Kafka.Task.useCreateWrite,
      Kafka.Task.WRITE_SCHEMAS,
      { config },
    );
    expect(tsk.config.autoStart).toBe(true);
  });

  it("should leave the cluster empty when several clusters exist", async () => {
    const rack = await createRack(client);
    await createTypedCluster(client, rack.key);
    await createTypedCluster(client, rack.key);
    const tsk = await createWithHook(Kafka.Task.useCreateRead, Kafka.Task.READ_SCHEMAS);
    expect(tsk.config.device).toBeUndefined();
  });
});
