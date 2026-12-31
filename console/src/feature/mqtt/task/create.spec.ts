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

import { MQTT } from "@/feature/mqtt";
import { createRack, createTypedBroker } from "@/feature/mqtt/testutil";
import { createWithHook } from "@/platform/task/testutil";

const client = createTestClient();

describe("MQTT.Task create", () => {
  it("should create a read task on the given broker", async () => {
    const dev = await createTypedBroker(client, (await createRack(client)).key);
    const tsk = await createWithHook(MQTT.Task.useCreateRead, MQTT.Task.READ_SCHEMAS, {
      deviceKey: dev.key,
    });
    expect(tsk.name).toMatch(/^MQTT read task( \(\d+\))?$/);
    expect(tsk.config.device).toBe(dev.key);
  });

  it("should create a write task on the given broker", async () => {
    const dev = await createTypedBroker(client, (await createRack(client)).key);
    const tsk = await createWithHook(
      MQTT.Task.useCreateWrite,
      MQTT.Task.WRITE_SCHEMAS,
      {
        deviceKey: dev.key,
      },
    );
    expect(tsk.config.device).toBe(dev.key);
  });

  it("should create an edge node task on the given broker", async () => {
    const dev = await createTypedBroker(client, (await createRack(client)).key);
    const tsk = await createWithHook(MQTT.Task.useCreateEdge, MQTT.Task.EDGE_SCHEMAS, {
      deviceKey: dev.key,
    });
    expect(tsk.config.device).toBe(dev.key);
  });
});
