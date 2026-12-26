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

import { RTSP } from "@/feature/rtsp";
import { createCamera, createRack } from "@/feature/rtsp/testutil";
import { createWithHook } from "@/platform/task/testutil";

const client = createTestClient();

const create = async (args: { deviceKey?: string; rackKey?: number }) =>
  await createWithHook(RTSP.Task.useCreateRead, RTSP.Task.READ_SCHEMAS, args);

describe("RTSP.Task.useCreateRead", async () => {
  const rack = await createRack(client);

  it("should create a read task on the given camera", async () => {
    const camera = await createCamera(client, rack.key);
    const { config } = await create({ deviceKey: camera.key });
    expect(config).toMatchObject({ device: camera.key, path: "" });
  });

  it("should take the only camera on the rack", async () => {
    const own = await createRack(client);
    const camera = await createCamera(client, own.key);
    expect((await create({ rackKey: own.key })).config.device).toBe(camera.key);
  });

  it("should leave the camera empty when the rack has several", async () => {
    await createCamera(client, rack.key);
    await createCamera(client, rack.key);
    expect((await create({ rackKey: rack.key })).config.device).toBeUndefined();
  });
});
