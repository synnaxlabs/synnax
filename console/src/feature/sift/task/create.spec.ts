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

import { Sift } from "@/feature/sift";
import { createSiftEnvironment } from "@/feature/sift/testutil";
import { createWithHook } from "@/platform/task/testutil";

const client = createTestClient();

describe("Sift.Task create", () => {
  it("should create a stream task on the given environment", async () => {
    const env = await createSiftEnvironment(client);
    const tsk = await createWithHook(
      Sift.Task.useCreateStream,
      Sift.Task.STREAM_SCHEMAS,
      { deviceKey: env.key },
    );
    expect(tsk.config.device).toBe(env.key);
  });

  it("should leave the environment empty when several environments exist", async () => {
    await createSiftEnvironment(client);
    await createSiftEnvironment(client);
    const tsk = await createWithHook(
      Sift.Task.useCreateStream,
      Sift.Task.STREAM_SCHEMAS,
    );
    expect(tsk.config.device).toBeUndefined();
  });

  it("should take the only environment on the rack", async () => {
    const rack = await client.racks.create({ name: uniqueName("sift_rack") });
    const env = await createSiftEnvironment(client, { rack: rack.key });
    await createSiftEnvironment(client);
    const tsk = await createWithHook(
      Sift.Task.useCreateStream,
      Sift.Task.STREAM_SCHEMAS,
      { rackKey: rack.key },
    );
    expect(tsk.config.device).toBe(env.key);
  });

  it("should leave the environment empty when the rack has several", async () => {
    const rack = await client.racks.create({ name: uniqueName("sift_rack") });
    await createSiftEnvironment(client, { rack: rack.key });
    await createSiftEnvironment(client, { rack: rack.key });
    const tsk = await createWithHook(
      Sift.Task.useCreateStream,
      Sift.Task.STREAM_SCHEMAS,
      { rackKey: rack.key },
    );
    expect(tsk.config.device).toBeUndefined();
  });
});
